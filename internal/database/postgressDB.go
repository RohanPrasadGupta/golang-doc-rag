package database

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresStore struct {
	pool *pgxpool.Pool
}

type Document struct {
	ID         string    `json:"id"`
	Filename   string    `json:"filename"`
	S3Path     string    `json:"s3_path"`
	ChunkCount int       `json:"chunk_count"`
	CreatedAt  time.Time `json:"created_at"`
}

type ResumeAnalysis struct {
	ID                        string   `json:"id,omitempty"`
	Filename                  string   `json:"filename,omitempty"`
	S3Path                    string   `json:"s3_path,omitempty"`
	ChunkCount                int      `json:"chunk_count,omitempty"`
	Skills                    []string `json:"skills"`
	ExperienceKeywords        []string `json:"experience_keywords"`
	JobTitles                 []string `json:"job_titles"`
	ProjectKeywords           []string `json:"project_keywords"`
	EducationKeywords         []string `json:"education_keywords"`
	Certifications            []string `json:"certifications"`
	DomainKeywords            []string `json:"domain_keywords"`
	SoftSkills                []string `json:"soft_skills"`
	ActionVerbs               []string `json:"action_verbs"`
	QuantifiedAchievements    []string `json:"quantified_achievements"`
	ExplicitYearsOfExperience []string `json:"explicit_years_of_experience"`
}

func NewPostgres(ctx context.Context) (*PostgresStore, error) {
	databaseURL := os.Getenv("POSTGRES_DATABASE_URL")
	if databaseURL == "" {
		return nil, fmt.Errorf("POSTGRES_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	err = pool.Ping(ctx)
	if err != nil {
		return nil, fmt.Errorf("ping pool: %w", err)
	}
	log.Println("connected to Postgres")
	store := &PostgresStore{pool: pool}
	if err := store.ensureJobApplicationsTable(ctx); err != nil {
		return nil, fmt.Errorf("ensure job_applications table: %w", err)
	}
	return store, nil
}

func (p *PostgresStore) Pool() *pgxpool.Pool {
	return p.pool
}

type JobApplication struct {
	ID             string    `json:"id"`
	ResumeID       string    `json:"resume_id"`
	ResumeFilename string    `json:"resume_filename"`
	JobTitle       string    `json:"job_title"`
	CompanyName    string    `json:"company_name"`
	Location       string    `json:"location"`
	WorkMode       string    `json:"work_mode"`
	MatchScore     int       `json:"match_score"`
	MissingSkills  []string  `json:"missing_skills"`
	Status         string    `json:"status"`
	AppliedAt      time.Time `json:"applied_at"`
}

func (p *PostgresStore) ensureJobApplicationsTable(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS job_applications (
			id              TEXT PRIMARY KEY,
			resume_id       TEXT NOT NULL DEFAULT '',
			resume_filename TEXT NOT NULL DEFAULT '',
			job_title       TEXT NOT NULL,
			company_name    TEXT NOT NULL DEFAULT '',
			location        TEXT NOT NULL DEFAULT '',
			work_mode       TEXT NOT NULL DEFAULT '',
			match_score     INTEGER NOT NULL DEFAULT 0,
			missing_skills  TEXT[] NOT NULL DEFAULT '{}',
			status          TEXT NOT NULL DEFAULT 'applied',
			applied_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)
	`)
	return err
}

func (p *PostgresStore) SaveJobApplication(ctx context.Context, app JobApplication) (JobApplication, error) {
	if app.Status == "" {
		app.Status = "applied"
	}
	if app.MissingSkills == nil {
		app.MissingSkills = []string{}
	}
	err := p.pool.QueryRow(ctx, `
		INSERT INTO job_applications (
			id, resume_id, resume_filename, job_title, company_name,
			location, work_mode, match_score, missing_skills, status
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING applied_at
	`,
		app.ID, app.ResumeID, app.ResumeFilename, app.JobTitle, app.CompanyName,
		app.Location, app.WorkMode, app.MatchScore, app.MissingSkills, app.Status,
	).Scan(&app.AppliedAt)
	if err != nil {
		return JobApplication{}, fmt.Errorf("insert job application: %w", err)
	}
	return app, nil
}

func (p *PostgresStore) ListJobApplications(ctx context.Context) ([]JobApplication, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, resume_id, resume_filename, job_title, company_name,
		       location, work_mode, match_score, missing_skills, status, applied_at
		FROM job_applications
		ORDER BY applied_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("query job applications: %w", err)
	}
	defer rows.Close()

	var apps []JobApplication
	for rows.Next() {
		var app JobApplication
		if err := rows.Scan(
			&app.ID, &app.ResumeID, &app.ResumeFilename, &app.JobTitle, &app.CompanyName,
			&app.Location, &app.WorkMode, &app.MatchScore, &app.MissingSkills, &app.Status, &app.AppliedAt,
		); err != nil {
			return nil, fmt.Errorf("scan job application: %w", err)
		}
		apps = append(apps, app)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate job applications: %w", err)
	}
	return apps, nil
}

func (p *PostgresStore) UpdateJobApplicationStatus(ctx context.Context, id, status string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE job_applications SET status = $1 WHERE id = $2`, status, id)
	if err != nil {
		return fmt.Errorf("update job application status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("job application not found")
	}
	return nil
}

func (p *PostgresStore) DeleteJobApplication(ctx context.Context, id string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM job_applications WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete job application: %w", err)
	}
	return nil
}

func (p *PostgresStore) SaveDocument(ctx context.Context, id, filename, s3Path string, chunkCount int) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO documents (id, filename, s3_path, chunk_count) VALUES ($1, $2, $3, $4)`,
		id, filename, s3Path, chunkCount,
	)
	if err != nil {
		return fmt.Errorf("insert document: %w", err)
	}
	return nil
}

func (p *PostgresStore) ListDocuments(ctx context.Context) ([]Document, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT id, filename, s3_path, chunk_count, created_at
		 FROM documents ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("query documents: %w", err)
	}
	defer rows.Close()

	var documents []Document
	for rows.Next() {
		var doc Document
		err := rows.Scan(&doc.ID, &doc.Filename, &doc.S3Path, &doc.ChunkCount, &doc.CreatedAt)
		if err != nil {
			return nil, fmt.Errorf("scan document: %w", err)
		}
		documents = append(documents, doc)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate documents: %w", err)
	}

	return documents, nil
}

func (p *PostgresStore) GetDocumentS3Path(ctx context.Context, id string) (string, error) {
	var s3Path string
	err := p.pool.QueryRow(ctx, `SELECT s3_path FROM documents WHERE id = $1`, id).Scan(&s3Path)
	if err != nil {
		return "", fmt.Errorf("get document s3_path: %w", err)
	}
	return s3Path, nil
}

func (p *PostgresStore) DeleteDocument(ctx context.Context, id string) error {
	_, err := p.pool.Exec(ctx,
		`DELETE FROM documents WHERE id = $1`,
		id,
	)
	if err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	return nil
}

func (p *PostgresStore) CountLocalRecords(ctx context.Context) (int, int, error) {
	var documents int
	var resumes int
	if err := p.pool.QueryRow(ctx, `SELECT COUNT(*) FROM documents WHERE s3_path LIKE 'local://%'`).Scan(&documents); err != nil {
		return 0, 0, fmt.Errorf("count local documents: %w", err)
	}
	if err := p.pool.QueryRow(ctx, `SELECT COUNT(*) FROM resume_analysis WHERE s3_path LIKE 'local://%'`).Scan(&resumes); err != nil {
		return 0, 0, fmt.Errorf("count local resumes: %w", err)
	}
	return documents, resumes, nil
}

func (p *PostgresStore) DeleteLocalRecords(ctx context.Context) error {
	if _, err := p.pool.Exec(ctx, `DELETE FROM documents WHERE s3_path LIKE 'local://%'`); err != nil {
		return fmt.Errorf("delete local documents: %w", err)
	}
	if _, err := p.pool.Exec(ctx, `DELETE FROM resume_analysis WHERE s3_path LIKE 'local://%'`); err != nil {
		return fmt.Errorf("delete local resumes: %w", err)
	}
	return nil
}

// resume analysis postgress functions

func (p *PostgresStore) SaveResumeAnalysis(
	ctx context.Context,
	id string,
	filename string,
	s3Path string,
	chunkCount int,
	extractedSkills ResumeAnalysis,
) error {

	_, err := p.pool.Exec(
		ctx,
		`
		INSERT INTO resume_analysis (
			id,
			filename,
			s3_path,
			chunk_count,
			skills,
			experience_keywords,
			job_titles,
			project_keywords,
			education_keywords,
			certifications,
			domain_keywords,
			soft_skills,
			action_verbs,
			quantified_achievements,
			explicit_years_of_experience
		)
		VALUES (
			$1,
			$2,
			$3,
			$4,
			$5,
			$6,
			$7,
			$8,
			$9,
			$10,
			$11,
			$12,
			$13,
			$14,
			$15
		)
		`,
		id,                                        // $1
		filename,                                  // $2
		s3Path,                                    // $3
		chunkCount,                                // $4
		extractedSkills.Skills,                    // $5
		extractedSkills.ExperienceKeywords,        // $6
		extractedSkills.JobTitles,                 // $7
		extractedSkills.ProjectKeywords,           // $8
		extractedSkills.EducationKeywords,         // $9
		extractedSkills.Certifications,            // $10
		extractedSkills.DomainKeywords,            // $11
		extractedSkills.SoftSkills,                // $12
		extractedSkills.ActionVerbs,               // $13
		extractedSkills.QuantifiedAchievements,    // $14
		extractedSkills.ExplicitYearsOfExperience, // $15
	)

	if err != nil {
		return fmt.Errorf("insert resume analysis: %w", err)
	}
	return nil
}

func (p *PostgresStore) GetResumeAnalysis(ctx context.Context, id string) (ResumeAnalysis, error) {
	row := p.pool.QueryRow(ctx,
		`SELECT skills, experience_keywords, job_titles, project_keywords, education_keywords, certifications, domain_keywords, soft_skills, action_verbs, quantified_achievements, explicit_years_of_experience FROM resume_analysis WHERE id = $1`,
		id,
	)
	var analysis ResumeAnalysis
	err := row.Scan(&analysis.Skills, &analysis.ExperienceKeywords, &analysis.JobTitles, &analysis.ProjectKeywords, &analysis.EducationKeywords, &analysis.Certifications, &analysis.DomainKeywords, &analysis.SoftSkills, &analysis.ActionVerbs, &analysis.QuantifiedAchievements, &analysis.ExplicitYearsOfExperience)
	if err != nil {
		return ResumeAnalysis{}, fmt.Errorf("scan resume analysis: %w", err)
	}
	return analysis, nil
}

func (p *PostgresStore) GetAllResumeAnalysis(ctx context.Context) ([]ResumeAnalysis, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT id, filename, s3_path, chunk_count,
		        skills, experience_keywords, job_titles, project_keywords, education_keywords,
		        certifications, domain_keywords, soft_skills, action_verbs,
		        quantified_achievements, explicit_years_of_experience
		 FROM resume_analysis
		 ORDER BY id DESC`)
	if err != nil {
		return nil, fmt.Errorf("query resume analysis: %w", err)
	}
	defer rows.Close()

	var analyses []ResumeAnalysis
	for rows.Next() {
		var analysis ResumeAnalysis
		err := rows.Scan(
			&analysis.ID,
			&analysis.Filename,
			&analysis.S3Path,
			&analysis.ChunkCount,
			&analysis.Skills,
			&analysis.ExperienceKeywords,
			&analysis.JobTitles,
			&analysis.ProjectKeywords,
			&analysis.EducationKeywords,
			&analysis.Certifications,
			&analysis.DomainKeywords,
			&analysis.SoftSkills,
			&analysis.ActionVerbs,
			&analysis.QuantifiedAchievements,
			&analysis.ExplicitYearsOfExperience,
		)
		if err != nil {
			return nil, fmt.Errorf("scan resume analysis: %w", err)
		}
		analyses = append(analyses, analysis)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate resume analysis: %w", err)
	}
	return analyses, nil
}

func (p *PostgresStore) GetResumeS3Path(ctx context.Context, id string) (string, error) {
	var s3Path string
	err := p.pool.QueryRow(ctx, `SELECT s3_path FROM resume_analysis WHERE id = $1`, id).Scan(&s3Path)
	if err != nil {
		return "", fmt.Errorf("get resume s3_path: %w", err)
	}
	return s3Path, nil
}

func (p *PostgresStore) DeleteResumeAnalysis(ctx context.Context, id string) error {
	_, err := p.pool.Exec(ctx,
		`DELETE FROM resume_analysis WHERE id = $1`,
		id,
	)
	if err != nil {
		return fmt.Errorf("delete resume analysis: %w", err)
	}
	return nil
}
