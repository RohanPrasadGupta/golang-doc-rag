package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RohanPrasadGupta/golang-doc-rag/internal/chunk"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/claude"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/database"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/embed"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/extract"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/imageproc"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/llm"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/pipeline"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/storage"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/usage"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/vectordb"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"
)

const (
	maxUploadBytes        = 10 << 20 // 10 MB
	maxImageRequestBytes  = maxUploadBytes + (1 << 20)
	maxWriterRequestBytes = 5*maxUploadBytes + (1 << 20)
	ingestTimeout         = 5 * time.Minute
	uploadRateLimit       = 10
	uploadRateWindow      = time.Minute
	aiRateLimit           = 20
	aiRateWindow          = time.Minute
	imageRateLimit        = 120
	imageRateWindow       = time.Minute
	ingestStatusTTL       = 30 * time.Minute
)

type Server struct {
	*chi.Mux
	bgWG    sync.WaitGroup
	runtime Runtime
}

func (s *Server) WaitForBackgroundJobs() {
	s.bgWG.Wait()
}

type Storage interface {
	Save(ctx context.Context, id string, data io.Reader, uploadType_ string) (string, error)
	AwsS3DeleteDocumt(ctx context.Context, s3Path string) error
}

type AskRequest struct {
	UserQuestion string `json:"question"`
	DocumentID   string `json:"document_id,omitempty"`
}

type CoverLetterRequest struct {
	ID             string `json:"id"`
	JobDescription string `json:"job_description"`
}

type NewResumeRequest struct {
	ID             string                 `json:"id"`
	UserUpdates    map[string]interface{} `json:"userUpdates"`
	JobDescription string                 `json:"job_description"`
}

type DeleteRequest struct {
	ID     string `json:"id"`
	S3Path string `json:"s3_path"`
}

type ScoreJDRequest struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

func allowedCORSOrigins() []string {
	raw := strings.TrimSpace(os.Getenv("ALLOWED_ORIGINS"))
	if raw == "" {
		return []string{"http://localhost:5173", "https://golang-doc-ai.netlify.app"}
	}
	parts := strings.Split(raw, ",")
	origins := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			origins = append(origins, trimmed)
		}
	}
	return origins
}

func isPDF(data []byte) bool {
	return bytes.HasPrefix(data, []byte("%PDF-"))
}

func NewServer(runtime Runtime) *Server {
	r := chi.NewRouter()
	s := &Server{Mux: r, runtime: runtime}
	postgresDB := runtime.Postgres
	tracker := newIngestTracker(ingestStatusTTL)

	r.Use(cors.Handler(cors.Options{
		AllowedOrigins: allowedCORSOrigins(),
		AllowedMethods: []string{"GET", "POST", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders: []string{"Content-Type", pipeline.HeaderName},
		ExposedHeaders: []string{
			"Content-Type",
			"X-Image-Width",
			"X-Image-Height",
			"X-Image-Quality",
			"X-Image-Warning",
		},
		AllowCredentials: false,
		MaxAge:           300,
	}))

	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(requestTimeout)

	uploadLimiter := newIPRateLimiter(uploadRateLimit, uploadRateWindow)
	aiLimiter := newIPRateLimiter(aiRateLimit, aiRateWindow)
	imageLimiter := newIPRateLimiter(imageRateLimit, imageRateWindow)

	r.Get("/ingest/status/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		job, ok := tracker.get(id)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]interface{}{
				"Status":  http.StatusNotFound,
				"Message": "Ingest job not found.",
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":  http.StatusOK,
			"ID":      id,
			"State":   job.State,
			"Error":   job.Error,
			"Message": job.State,
			"Usage":   job.Usage,
		})
	})

	r.With(uploadLimiter.middleware, limitRequestBody(maxUploadBytes)).Post("/documents", func(w http.ResponseWriter, r *http.Request) {
		resolved, err := s.runtime.resolve(r)
		if err != nil {
			writePipelineError(w, err)
			return
		}
		file, handler, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Failed to get file!",
			})
			return
		}
		defer file.Close()

		data, err := readUpload(file, maxUploadBytes)
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]interface{}{
				"Status":  http.StatusRequestEntityTooLarge,
				"Message": "File too large! Maximum upload size is 10MB.",
			})
			return
		}

		if !isPDF(data) {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Only valid PDF files are supported.",
			})
			return
		}

		id := uuid.New().String()
		filename := handler.Filename
		size := int64(len(data))

		tracker.set(id, "processing", "")
		s.bgWG.Add(1)
		go func() {
			defer s.bgWG.Done()
			processDocumentUpload(resolved, postgresDB, tracker, id, filename, data)
		}()

		writeJSON(w, http.StatusAccepted, map[string]interface{}{
			"Status":  http.StatusAccepted,
			"Message": "Upload accepted, processing in background.",
			"ID":      id,
			"File":    filename,
			"Size":    size,
		})
	})

	r.Get("/documents", func(w http.ResponseWriter, r *http.Request) {
		settings, err := pipeline.FromRequest(r)
		if err != nil {
			writePipelineError(w, err)
			return
		}
		documents, err := postgresDB.ListDocuments(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to list documents!",
			})
			return
		}
		filtered := make([]database.Document, 0, len(documents))
		for _, doc := range documents {
			if pipeline.MatchesStorage(doc.S3Path, settings.StorageMode) {
				filtered = append(filtered, doc)
			}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":    http.StatusOK,
			"Message":   "Documents listed successfully!",
			"Documents": filtered,
		})
	})

	r.Delete("/documents", func(w http.ResponseWriter, r *http.Request) {
		var req DeleteRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid JSON body!",
			})
			return
		}
		if req.ID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "ID is required!",
			})
			return
		}

		s3Path, err := postgresDB.GetDocumentS3Path(r.Context(), req.ID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeJSON(w, http.StatusNotFound, map[string]interface{}{
					"Status":  http.StatusNotFound,
					"Message": "Document not found!",
				})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to look up document!",
			})
			return
		}

		files, vectors, err := s.runtime.filesForPath(s3Path)
		if err != nil {
			writePipelineError(w, err)
			return
		}

		if err := files.AwsS3DeleteDocumt(r.Context(), s3Path); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to delete document from storage!",
			})
			return
		}

		if err := postgresDB.DeleteDocument(r.Context(), req.ID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to delete document from database!",
			})
			return
		}

		if err := vectors.Delete(r.Context(), vectordb.NamespaceDocuments, req.ID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to delete document vectors!",
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":   http.StatusOK,
			"Message":  "Document deleted successfully!",
			"Document": req.ID,
			"S3Path":   s3Path,
		})
	})

	r.With(aiLimiter.middleware).Post("/ask", func(w http.ResponseWriter, r *http.Request) {
		resolved, err := s.runtime.resolve(r)
		if err != nil {
			writePipelineError(w, err)
			return
		}
		var req AskRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid JSON body!",
			})
			return
		}

		if req.UserQuestion == "" {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Question is required!",
			})
			return
		}

		embeddedQuestion, embedUsage, err := embed.EmbedTextsWithUsage(r.Context(), resolved.settings, []string{req.UserQuestion}, embed.InputTypeQuery)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to embed question!",
			})
			return
		}

		matches, err := resolved.vectors.Query(r.Context(), vectordb.NamespaceDocuments, embeddedQuestion[0], 5, req.DocumentID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to fetch similar chunks!",
			})
			return
		}

		const minScore = 0.3

		relevant := make([]vectordb.Match, 0, len(matches))
		for _, m := range matches {
			if m.Score >= minScore {
				relevant = append(relevant, m)
			}
		}

		if len(relevant) == 0 {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"Status":   http.StatusOK,
				"Question": req.UserQuestion,
				"Answer":   "I couldn't find anything relevant in the uploaded documents.",
				"Usage":    embedUsage,
			})
			return
		}

		var combined strings.Builder
		for _, match := range relevant {
			combined.WriteString(match.Text)
			combined.WriteByte('\n')
		}

		claudeResponse, answerUsage, err := claude.Query(r.Context(), req.UserQuestion, combined.String())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to query Claude!",
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":   http.StatusOK,
			"Question": req.UserQuestion,
			"Answer":   claudeResponse,
			"Usage":    embedUsage.Add(answerUsage),
		})
	})

	r.With(uploadLimiter.middleware, limitRequestBody(maxUploadBytes)).Post("/resumeAnalysis/upload", func(w http.ResponseWriter, r *http.Request) {
		resolved, err := s.runtime.resolve(r)
		if err != nil {
			writePipelineError(w, err)
			return
		}
		file, handler, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Failed to get file!",
			})
			return
		}
		defer file.Close()

		data, err := readUpload(file, maxUploadBytes)
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]interface{}{
				"Status":  http.StatusRequestEntityTooLarge,
				"Message": "File too large! Maximum upload size is 10MB.",
			})
			return
		}

		if !isPDF(data) {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Only valid PDF resumes are supported.",
			})
			return
		}

		id := uuid.New().String()
		filename := handler.Filename
		size := int64(len(data))

		tracker.set(id, "processing", "")
		s.bgWG.Add(1)
		go func() {
			defer s.bgWG.Done()
			processResumeUpload(resolved, postgresDB, tracker, id, filename, data)
		}()

		writeJSON(w, http.StatusAccepted, map[string]interface{}{
			"Status":  http.StatusAccepted,
			"Message": "Resume upload accepted, processing in background.",
			"ID":      id,
			"File":    filename,
			"Size":    size,
		})
	})

	r.Get("/resumeAnalysis/get/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		analysis, err := postgresDB.GetResumeAnalysis(r.Context(), id)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeJSON(w, http.StatusNotFound, map[string]interface{}{
					"Status":  http.StatusNotFound,
					"Message": "Resume analysis not found!",
				})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to get resume analysis!",
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":   http.StatusOK,
			"Message":  "Resume analysis fetched successfully!",
			"Analysis": analysis,
		})
	})

	r.Get("/resumeAnalysis/getAll", func(w http.ResponseWriter, r *http.Request) {
		settings, err := pipeline.FromRequest(r)
		if err != nil {
			writePipelineError(w, err)
			return
		}
		analyses, err := postgresDB.GetAllResumeAnalysis(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to get all resume analyses!",
			})
			return
		}
		filtered := make([]database.ResumeAnalysis, 0, len(analyses))
		for _, analysis := range analyses {
			if pipeline.MatchesStorage(analysis.S3Path, settings.StorageMode) {
				filtered = append(filtered, analysis)
			}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":   http.StatusOK,
			"Message":  "All resume analyses fetched successfully!",
			"Analyses": filtered,
		})
	})

	r.Delete("/resumeAnalysis/delete", func(w http.ResponseWriter, r *http.Request) {
		var req DeleteRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid JSON body!",
			})
			return
		}
		if req.ID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "ID is required!",
			})
			return
		}

		s3Path, err := postgresDB.GetResumeS3Path(r.Context(), req.ID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeJSON(w, http.StatusNotFound, map[string]interface{}{
					"Status":  http.StatusNotFound,
					"Message": "Resume analysis not found!",
				})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to look up resume analysis!",
			})
			return
		}

		files, vectors, err := s.runtime.filesForPath(s3Path)
		if err != nil {
			writePipelineError(w, err)
			return
		}

		if err := files.AwsS3DeleteDocumt(r.Context(), s3Path); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to delete resume from storage!",
			})
			return
		}

		if err := postgresDB.DeleteResumeAnalysis(r.Context(), req.ID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to delete resume analysis!",
			})
			return
		}

		if err := vectors.Delete(r.Context(), vectordb.NamespaceResumes, req.ID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to delete resume vectors!",
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":   http.StatusOK,
			"Message":  "Resume data deleted successfully!",
			"Document": req.ID,
			"S3Path":   s3Path,
		})
	})

	r.With(aiLimiter.middleware).Post("/resumeAnalysis/score_jd", func(w http.ResponseWriter, r *http.Request) {
		var req ScoreJDRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid JSON body!",
			})
			return
		}
		if req.Content == "" {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Content is required!",
			})
			return
		}
		if req.ID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "ID is required!",
			})
			return
		}

		var (
			jdReport        string
			userInformation database.ResumeAnalysis
		)

		g, gctx := errgroup.WithContext(r.Context())
		var extractUsage usage.Counts
		g.Go(func() error {
			var err error
			jdReport, extractUsage, err = claude.QueryJDExtraction(gctx, req.Content)
			return err
		})
		g.Go(func() error {
			var err error
			userInformation, err = postgresDB.GetResumeAnalysis(gctx, req.ID)
			return err
		})

		if err := g.Wait(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to prepare JD scoring!",
			})
			return
		}

		userInformationJSON, err := json.Marshal(userInformation)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to marshal user information!",
			})
			return
		}

		jdScoring, scoreUsage, err := claude.QueryJDScoring(r.Context(), string(userInformationJSON), jdReport)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to score JD!",
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":          http.StatusOK,
			"Message":         "JD scored successfully!",
			"jdReport":        jdReport,
			"JDScoring":       jdScoring,
			"userInformation": req.ID,
			"Usage":           extractUsage.Add(scoreUsage),
		})
	})

	r.With(aiLimiter.middleware).Post("/resumeAnalysis/cover_letter", func(w http.ResponseWriter, r *http.Request) {
		var req CoverLetterRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid JSON body!",
			})
			return
		}

		if req.ID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "ID is required!",
			})
			return
		}

		if req.JobDescription == "" {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Job description is required!",
			})
			return
		}

		userInformation, err := postgresDB.GetResumeAnalysis(r.Context(), req.ID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to get user information!",
			})
			return
		}

		userInformationJSON, err := json.Marshal(userInformation)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to marshal user information!",
			})
			return
		}

		coverLetter, coverUsage, err := claude.QueryJOBCoverLetter(r.Context(), string(userInformationJSON), req.JobDescription)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to generate cover letter!",
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":      http.StatusOK,
			"Message":     "Cover letter generated successfully!",
			"CoverLetter": coverLetter,
			"Usage":       coverUsage,
		})
	})

	r.With(aiLimiter.middleware).Post("/resumeAnalysis/new_resume", func(w http.ResponseWriter, r *http.Request) {
		var req NewResumeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid JSON body!",
			})
			return
		}
		if req.UserUpdates == nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "User updates are required!",
			})
			return
		}
		if req.ID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "ID is required!",
			})
			return
		}

		if req.JobDescription == "" {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Job description is required!",
			})
			return
		}

		userInformation, err := postgresDB.GetResumeAnalysis(r.Context(), req.ID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to get user information!",
			})
			return
		}

		userInformationJSON, err := json.Marshal(userInformation)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to marshal user information!",
			})
			return
		}

		userUpdatesJSON, err := json.MarshalIndent(req.UserUpdates, "", "  ")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to marshal user updates!",
			})
			return
		}

		resumeLatexCode, resumeUsage, err := claude.QueryNewResume(r.Context(), string(userInformationJSON), string(userUpdatesJSON), req.JobDescription)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to generate new resume!",
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":          http.StatusOK,
			"Message":         "New resume generated successfully!",
			"ResumeLatexCode": resumeLatexCode,
			"Usage":           resumeUsage,
		})
	})

	r.Get("/applications", func(w http.ResponseWriter, r *http.Request) {
		apps, err := postgresDB.ListJobApplications(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to list job applications!",
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":       http.StatusOK,
			"Message":      "Job applications listed successfully!",
			"Applications": apps,
		})
	})

	r.Post("/applications", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ResumeID       string   `json:"resume_id"`
			ResumeFilename string   `json:"resume_filename"`
			JobTitle       string   `json:"job_title"`
			CompanyName    string   `json:"company_name"`
			Location       string   `json:"location"`
			WorkMode       string   `json:"work_mode"`
			MatchScore     int      `json:"match_score"`
			MissingSkills  []string `json:"missing_skills"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid JSON body!",
			})
			return
		}
		if strings.TrimSpace(req.JobTitle) == "" {
			req.JobTitle = "Untitled Role"
		}

		saved, err := postgresDB.SaveJobApplication(r.Context(), database.JobApplication{
			ID:             uuid.New().String(),
			ResumeID:       req.ResumeID,
			ResumeFilename: req.ResumeFilename,
			JobTitle:       strings.TrimSpace(req.JobTitle),
			CompanyName:    strings.TrimSpace(req.CompanyName),
			Location:       strings.TrimSpace(req.Location),
			WorkMode:       strings.TrimSpace(req.WorkMode),
			MatchScore:     req.MatchScore,
			MissingSkills:  req.MissingSkills,
			Status:         "applied",
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to save job application!",
			})
			return
		}

		writeJSON(w, http.StatusCreated, map[string]interface{}{
			"Status":      http.StatusCreated,
			"Message":     "Job application saved to tracker!",
			"Application": saved,
		})
	})

	r.Patch("/applications/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		var req struct {
			Status string `json:"status"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid JSON body!",
			})
			return
		}
		switch req.Status {
		case "applied", "interviewing", "offer", "rejected":
		default:
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid status. Must be applied, interviewing, offer, or rejected.",
			})
			return
		}

		if err := postgresDB.UpdateJobApplicationStatus(r.Context(), id, req.Status); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]interface{}{
				"Status":  http.StatusNotFound,
				"Message": "Job application not found!",
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":  http.StatusOK,
			"Message": "Application status updated!",
		})
	})

	r.Delete("/applications/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		if err := postgresDB.DeleteJobApplication(r.Context(), id); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Failed to delete job application!",
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":  http.StatusOK,
			"Message": "Job application deleted!",
		})
	})

	r.With(imageLimiter.middleware, limitRequestBody(maxImageRequestBytes)).Post("/images/process", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(maxImageRequestBytes); err != nil {
			status := http.StatusBadRequest
			message := "Failed to read image upload!"
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				status = http.StatusRequestEntityTooLarge
				message = "File too large! Maximum upload size is 10MB."
			}
			writeJSON(w, status, map[string]interface{}{
				"Status":  status,
				"Message": message,
			})
			return
		}

		file, _, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Failed to get file!",
			})
			return
		}
		defer file.Close()

		data, err := readUpload(file, maxUploadBytes)
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]interface{}{
				"Status":  http.StatusRequestEntityTooLarge,
				"Message": "File too large! Maximum upload size is 10MB.",
			})
			return
		}

		opts := imageproc.Options{}
		if raw := strings.TrimSpace(r.FormValue("options")); raw != "" {
			if err := json.Unmarshal([]byte(raw), &opts); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]interface{}{
					"Status":  http.StatusBadRequest,
					"Message": "Invalid image options!",
				})
				return
			}
		}

		result, err := imageproc.Process(data, opts)
		if err != nil {
			status := http.StatusInternalServerError
			message := "Failed to process image!"
			switch {
			case errors.Is(err, imageproc.ErrTooLarge):
				status = http.StatusRequestEntityTooLarge
				message = err.Error()
			case errors.Is(err, imageproc.ErrUnsupported), errors.Is(err, imageproc.ErrInvalid), errors.Is(err, imageproc.ErrBackground):
				status = http.StatusBadRequest
				message = err.Error()
			}
			writeJSON(w, status, map[string]interface{}{
				"Status":  status,
				"Message": message,
			})
			return
		}

		w.Header().Set("Content-Type", result.ContentType)
		w.Header().Set("X-Image-Width", strconv.Itoa(result.Width))
		w.Header().Set("X-Image-Height", strconv.Itoa(result.Height))
		w.Header().Set("X-Image-Quality", strconv.FormatFloat(result.Quality, 'f', 3, 64))
		if result.Warning != "" {
			w.Header().Set("X-Image-Warning", result.Warning)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(result.Data)
	})

	llmClient := llm.NewClient()

	r.With(aiLimiter.middleware).Post("/llm/test", func(w http.ResponseWriter, r *http.Request) {
		var conn llm.Connection
		if err := json.NewDecoder(r.Body).Decode(&conn); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid JSON body!",
			})
			return
		}
		normalized, normErr := conn.Normalized()
		if normErr != nil {
			writeLLMError(w, normErr)
			return
		}
		reply, testUsage, err := llmClient.CompleteWithUsage(r.Context(), normalized, "You are a connection tester.", "Reply with the single word OK.", 32)
		if err != nil {
			writeLLMError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":  http.StatusOK,
			"Message": "Connection succeeded.",
			"Reply":   reply,
			"Usage":   testUsage,
		})
	})

	r.With(aiLimiter.middleware).Post("/llm/models", func(w http.ResponseWriter, r *http.Request) {
		var conn llm.Connection
		if err := json.NewDecoder(r.Body).Decode(&conn); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{
				"Status":  http.StatusBadRequest,
				"Message": "Invalid JSON body!",
			})
			return
		}
		models, err := llmClient.ListModels(r.Context(), conn)
		if err != nil {
			writeLLMError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":  http.StatusOK,
			"Message": "Models loaded.",
			"Models":  models,
		})
	})

	r.With(aiLimiter.middleware, limitRequestBody(maxWriterRequestBytes)).Post("/writer/generate", func(w http.ResponseWriter, r *http.Request) {
		conn, req, err := readWriterRequest(r)
		if err != nil {
			writeLLMError(w, err)
			return
		}
		req = req.WithFallbackSource()
		if err := req.Validate(); err != nil {
			writeLLMError(w, err)
			return
		}
		text, draftUsage, err := llmClient.CompleteWithUsage(
			r.Context(),
			conn,
			llm.WriterSystemPrompt(),
			llm.WriterUserPrompt(req),
			llm.MaxTokensForWordCount(req.WordCount),
		)
		if err != nil {
			writeLLMError(w, err)
			return
		}
		suggestions := []llm.LineSuggestion{}
		totalUsage := draftUsage
		if raw, suggestUsage, suggestErr := llmClient.CompleteWithUsage(
			r.Context(),
			conn,
			llm.WriterSuggestionSystemPrompt(),
			llm.WriterSuggestionUserPrompt(text),
			llm.MaxTokensForSuggestions(),
		); suggestErr == nil {
			totalUsage = totalUsage.Add(suggestUsage)
			if parsed := llm.ParseWriterSuggestions(raw); parsed != nil {
				suggestions = parsed
			}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":      http.StatusOK,
			"Message":     "Document generated.",
			"Text":        text,
			"WordCount":   llm.CountWords(text),
			"Suggestions": suggestions,
			"Usage":       totalUsage,
		})
	})

	r.Get("/storage/local", func(w http.ResponseWriter, r *http.Request) {
		stats, err := s.localStorageStats(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Could not measure local storage.",
			})
			return
		}
		writeJSON(w, http.StatusOK, stats)
	})

	r.Delete("/storage/local", func(w http.ResponseWriter, r *http.Request) {
		if err := s.clearLocalStorage(r.Context()); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"Status":  http.StatusInternalServerError,
				"Message": "Could not clear local storage.",
			})
			return
		}
		stats, err := s.localStorageStats(r.Context())
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"Status":  http.StatusOK,
				"Message": "Local storage cleared.",
			})
			return
		}
		stats["Message"] = "Local storage cleared."
		writeJSON(w, http.StatusOK, stats)
	})

	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		databaseReady := false
		if postgresDB != nil && postgresDB.Pool() != nil {
			databaseReady = postgresDB.Pool().Ping(r.Context()) == nil
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"Status":        http.StatusOK,
			"Message":       "Server is running!",
			"Database":      "postgres",
			"DatabaseReady": databaseReady,
			"LocalStorage":  s.runtime.LocalStore != nil && s.runtime.LocalVectors != nil,
			"ApiStorage":    s.runtime.APIStorage,
			"ApiVectors":    s.runtime.APIVectorsOn,
		})
	})

	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]interface{}{"Status": http.StatusOK, "Message": "Server is running!"})
	})

	return s
}

func processDocumentUpload(
	resolved resolvedPipeline,
	postgresDB *database.PostgresStore,
	tracker *ingestTracker,
	id, filename string,
	data []byte,
) {
	ctx, cancel := context.WithTimeout(context.Background(), ingestTimeout)
	defer cancel()

	content, err := extract.ExtractText(data)
	if err != nil {
		log.Printf("document %s: extract failed: %v", id, err)
		tracker.set(id, "failed", "Failed to extract text from PDF.")
		return
	}

	chunks := chunk.SplitText(content, 1000, 200)
	embeddings, embedUsage, err := embed.EmbedTextsWithUsage(ctx, resolved.settings, chunks, embed.InputTypeDocument)
	if err != nil {
		log.Printf("document %s: embed failed: %v", id, err)
		tracker.set(id, "failed", "Failed to generate embeddings.")
		return
	}

	if err := resolved.vectors.Upsert(ctx, vectordb.NamespaceDocuments, id, chunks, embeddings); err != nil {
		log.Printf("document %s: vector upsert failed: %v", id, err)
		tracker.set(id, "failed", "Failed to index document.")
		return
	}

	path, err := resolved.files.Save(ctx, id, bytes.NewReader(data), "document")
	if err != nil {
		log.Printf("document %s: storage save failed: %v", id, err)
		_ = resolved.vectors.Delete(ctx, vectordb.NamespaceDocuments, id)
		tracker.set(id, "failed", "Failed to store document.")
		return
	}

	if err := postgresDB.SaveDocument(ctx, id, filename, path, len(chunks)); err != nil {
		log.Printf("document %s: postgres save failed: %v", id, err)
		_ = resolved.files.AwsS3DeleteDocumt(ctx, path)
		_ = resolved.vectors.Delete(ctx, vectordb.NamespaceDocuments, id)
		tracker.set(id, "failed", "Failed to save document metadata.")
		return
	}

	tracker.setWithUsage(id, "ready", "", embedUsage)
	log.Printf("document %s: processing complete (%d chunks)", id, len(chunks))
}

func processResumeUpload(
	resolved resolvedPipeline,
	postgresDB *database.PostgresStore,
	tracker *ingestTracker,
	id, filename string,
	data []byte,
) {
	ctx, cancel := context.WithTimeout(context.Background(), ingestTimeout)
	defer cancel()

	content, err := extract.ExtractText(data)
	if err != nil {
		log.Printf("resume %s: extract failed: %v", id, err)
		tracker.set(id, "failed", "Failed to extract text from PDF resume.")
		return
	}

	chunks := chunk.SplitText(content, 1000, 200)

	var (
		embeddings          [][]float64
		extractedSkillsJSON string
		embedUsage          usage.Counts
		extractUsage        usage.Counts
	)

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		embeddings, embedUsage, err = embed.EmbedTextsWithUsage(gctx, resolved.settings, chunks, embed.InputTypeDocument)
		return err
	})
	g.Go(func() error {
		var err error
		extractedSkillsJSON, extractUsage, err = claude.QueryResumeExtraction(gctx, content)
		return err
	})
	if err := g.Wait(); err != nil {
		log.Printf("resume %s: embed/extract failed: %v", id, err)
		tracker.set(id, "failed", "Failed to analyze resume.")
		return
	}

	var analysisDataJson database.ResumeAnalysis
	if err := json.Unmarshal([]byte(extractedSkillsJSON), &analysisDataJson); err != nil {
		log.Printf("resume %s: parse extracted skills failed: %v", id, err)
		tracker.set(id, "failed", "Failed to parse resume analysis.")
		return
	}

	if err := resolved.vectors.Upsert(ctx, vectordb.NamespaceResumes, id, chunks, embeddings); err != nil {
		log.Printf("resume %s: vector upsert failed: %v", id, err)
		tracker.set(id, "failed", "Failed to index resume.")
		return
	}

	path, err := resolved.files.Save(ctx, id, bytes.NewReader(data), "resume_analysis")
	if err != nil {
		log.Printf("resume %s: storage save failed: %v", id, err)
		_ = resolved.vectors.Delete(ctx, vectordb.NamespaceResumes, id)
		tracker.set(id, "failed", "Failed to store resume.")
		return
	}

	if err := postgresDB.SaveResumeAnalysis(ctx, id, filename, path, len(chunks), analysisDataJson); err != nil {
		log.Printf("resume %s: postgres save failed: %v", id, err)
		_ = resolved.files.AwsS3DeleteDocumt(ctx, path)
		_ = resolved.vectors.Delete(ctx, vectordb.NamespaceResumes, id)
		tracker.set(id, "failed", "Failed to save resume analysis.")
		return
	}

	tracker.setWithUsage(id, "ready", "", embedUsage.Add(extractUsage))
	log.Printf("resume %s: processing complete (%d chunks)", id, len(chunks))
}

func readUpload(r io.Reader, maxBytes int64) ([]byte, error) {
	limited := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errUploadTooLarge
	}
	return data, nil
}

var errUploadTooLarge = &uploadTooLargeError{}

type uploadTooLargeError struct{}

func (e *uploadTooLargeError) Error() string { return "upload too large" }

func requestTimeout(next http.Handler) http.Handler {
	standard := middleware.Timeout(2 * time.Minute)
	writer := middleware.Timeout(9 * time.Minute)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/writer/generate" {
			writer(next).ServeHTTP(w, r)
			return
		}
		standard(next).ServeHTTP(w, r)
	})
}

func limitRequestBody(maxBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			next.ServeHTTP(w, r)
		})
	}
}

func writeLLMError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	if errors.Is(err, llm.ErrInvalid) || errors.Is(err, errUploadTooLarge) {
		status = http.StatusBadRequest
	}
	if errors.Is(err, errUploadTooLarge) {
		status = http.StatusRequestEntityTooLarge
	}
	message := err.Error()
	if message == "" {
		message = "The model request failed."
	}
	writeJSON(w, status, map[string]interface{}{
		"Status":  status,
		"Message": message,
	})
}

type writerGenerateRequest struct {
	llm.Connection
	llm.WriteRequest
}

func readWriterRequest(r *http.Request) (llm.Connection, llm.WriteRequest, error) {
	contentType := r.Header.Get("Content-Type")
	if strings.HasPrefix(contentType, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxWriterRequestBytes); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				return llm.Connection{}, llm.WriteRequest{}, errUploadTooLarge
			}
			return llm.Connection{}, llm.WriteRequest{}, fmt.Errorf("%w: could not read the upload", llm.ErrInvalid)
		}
		var payload writerGenerateRequest
		if raw := strings.TrimSpace(r.FormValue("options")); raw != "" {
			if err := json.Unmarshal([]byte(raw), &payload); err != nil {
				return llm.Connection{}, llm.WriteRequest{}, fmt.Errorf("%w: invalid writer options", llm.ErrInvalid)
			}
		}
		pasted := strings.TrimSpace(payload.SourceText)
		if text, ok, err := readWriterPDF(r, "file"); err != nil {
			return llm.Connection{}, llm.WriteRequest{}, err
		} else if ok {
			if pasted != "" {
				payload.SourceText = pasted + "\n\n" + text
			} else {
				payload.SourceText = text
			}
		}
		extras, err := readWriterAttachments(r)
		if err != nil {
			return llm.Connection{}, llm.WriteRequest{}, err
		}
		payload.AdditionalDocuments = extras
		return payload.Connection, payload.WriteRequest, nil
	}

	var payload writerGenerateRequest
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		return llm.Connection{}, llm.WriteRequest{}, fmt.Errorf("%w: invalid JSON body", llm.ErrInvalid)
	}
	return payload.Connection, payload.WriteRequest, nil
}

func readWriterAttachments(r *http.Request) ([]string, error) {
	var documents []string
	for _, field := range []string{"attachment1", "attachment2", "attachment3", "attachment4", "attachments"} {
		texts, err := readWriterPDFField(r, field)
		if err != nil {
			return nil, err
		}
		documents = append(documents, texts...)
		if len(documents) > llm.MaxAdditionalDocuments {
			return nil, fmt.Errorf("%w: upload at most %d additional documents", llm.ErrInvalid, llm.MaxAdditionalDocuments)
		}
	}
	return documents, nil
}

func readWriterPDFField(r *http.Request, field string) ([]string, error) {
	if r.MultipartForm == nil {
		text, ok, err := readWriterPDF(r, field)
		if err != nil || !ok {
			return nil, err
		}
		return []string{text}, nil
	}
	headers := r.MultipartForm.File[field]
	if len(headers) == 0 {
		return nil, nil
	}
	texts := make([]string, 0, len(headers))
	for _, header := range headers {
		file, err := header.Open()
		if err != nil {
			return nil, fmt.Errorf("%w: could not read the uploaded PDF", llm.ErrInvalid)
		}
		text, err := extractWriterPDF(file)
		_ = file.Close()
		if err != nil {
			return nil, err
		}
		texts = append(texts, text)
	}
	return texts, nil
}

func extractWriterPDF(file io.Reader) (string, error) {
	data, err := readUpload(file, maxUploadBytes)
	if err != nil {
		return "", err
	}
	if !isPDF(data) {
		return "", fmt.Errorf("%w: only PDF uploads are supported", llm.ErrInvalid)
	}
	text, err := extract.ExtractText(data)
	if err != nil {
		return "", fmt.Errorf("%w: could not read text from that PDF", llm.ErrInvalid)
	}
	return text, nil
}

func readWriterPDF(r *http.Request, field string) (string, bool, error) {
	file, _, err := r.FormFile(field)
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("%w: could not read the uploaded PDF", llm.ErrInvalid)
	}
	defer file.Close()
	text, err := extractWriterPDF(file)
	if err != nil {
		return "", false, err
	}
	return text, true, nil
}

func writeJSON(w http.ResponseWriter, status int, payload map[string]interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

type ipRateLimiter struct {
	mu       sync.Mutex
	visitors map[string]*visitor
	limit    int
	window   time.Duration
}

type visitor struct {
	count       int
	windowStart time.Time
}

func newIPRateLimiter(limit int, window time.Duration) *ipRateLimiter {
	rl := &ipRateLimiter{
		visitors: make(map[string]*visitor),
		limit:    limit,
		window:   window,
	}
	go rl.cleanup()
	return rl
}

func (rl *ipRateLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if !rl.allow(ip) {
			writeJSON(w, http.StatusTooManyRequests, map[string]interface{}{
				"Status":  http.StatusTooManyRequests,
				"Message": "Rate limit exceeded. Try again later.",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (rl *ipRateLimiter) allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	v, ok := rl.visitors[ip]
	if !ok || now.Sub(v.windowStart) >= rl.window {
		rl.visitors[ip] = &visitor{count: 1, windowStart: now}
		return true
	}
	if v.count >= rl.limit {
		return false
	}
	v.count++
	return true
}

func (rl *ipRateLimiter) cleanup() {
	ticker := time.NewTicker(rl.window)
	defer ticker.Stop()
	for range ticker.C {
		rl.mu.Lock()
		now := time.Now()
		for ip, v := range rl.visitors {
			if now.Sub(v.windowStart) >= rl.window {
				delete(rl.visitors, ip)
			}
		}
		rl.mu.Unlock()
	}
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		return strings.TrimSpace(parts[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type ingestJob struct {
	State     string
	Error     string
	Usage     usage.Counts
	UpdatedAt time.Time
}

type ingestTracker struct {
	mu   sync.RWMutex
	jobs map[string]ingestJob
	ttl  time.Duration
}

func newIngestTracker(ttl time.Duration) *ingestTracker {
	t := &ingestTracker{
		jobs: make(map[string]ingestJob),
		ttl:  ttl,
	}
	go t.cleanup()
	return t
}

func (t *ingestTracker) set(id, state, errMsg string) {
	t.setWithUsage(id, state, errMsg, usage.Counts{})
}

func (t *ingestTracker) setWithUsage(id, state, errMsg string, counts usage.Counts) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.jobs[id] = ingestJob{
		State:     state,
		Error:     errMsg,
		Usage:     counts,
		UpdatedAt: time.Now(),
	}
}

func (t *ingestTracker) get(id string) (ingestJob, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	job, ok := t.jobs[id]
	return job, ok
}

func (t *ingestTracker) cleanup() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		t.mu.Lock()
		now := time.Now()
		for id, job := range t.jobs {
			if now.Sub(job.UpdatedAt) >= t.ttl {
				delete(t.jobs, id)
			}
		}
		t.mu.Unlock()
	}
}

func (s *Server) localStorageStats(ctx context.Context) (map[string]interface{}, error) {
	fileBytes := int64(0)
	fileCount := 0
	if localStore, ok := s.runtime.LocalStore.(*storage.LocalStorage); ok {
		bytes, files, err := localStore.Usage()
		if err != nil {
			return nil, err
		}
		fileBytes = bytes
		fileCount = files
	}

	vectorCount := 0
	vectorBytes := int64(0)
	if localVectors, ok := s.runtime.LocalVectors.(*vectordb.LocalStore); ok {
		count, bytes, err := localVectors.Usage(ctx)
		if err != nil {
			return nil, err
		}
		vectorCount = count
		vectorBytes = bytes
	}

	documents := 0
	resumes := 0
	if s.runtime.Postgres != nil {
		docCount, resumeCount, err := s.runtime.Postgres.CountLocalRecords(ctx)
		if err != nil {
			return nil, err
		}
		documents = docCount
		resumes = resumeCount
	}

	return map[string]interface{}{
		"Status":      http.StatusOK,
		"Message":     "Local storage measured.",
		"Available":   s.runtime.LocalStore != nil && s.runtime.LocalVectors != nil,
		"FileBytes":   fileBytes,
		"FileCount":   fileCount,
		"VectorBytes": vectorBytes,
		"VectorCount": vectorCount,
		"Documents":   documents,
		"Resumes":     resumes,
		"TotalBytes":  fileBytes + vectorBytes,
	}, nil
}

func (s *Server) clearLocalStorage(ctx context.Context) error {
	if localStore, ok := s.runtime.LocalStore.(*storage.LocalStorage); ok {
		if err := localStore.Clear(); err != nil {
			return err
		}
	}
	if localVectors, ok := s.runtime.LocalVectors.(*vectordb.LocalStore); ok {
		if err := localVectors.ClearAll(ctx); err != nil {
			return err
		}
	}
	if s.runtime.Postgres != nil {
		return s.runtime.Postgres.DeleteLocalRecords(ctx)
	}
	return nil
}
