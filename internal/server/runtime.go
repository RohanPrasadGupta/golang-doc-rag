package server

import (
	"fmt"
	"net/http"

	"github.com/RohanPrasadGupta/golang-doc-rag/internal/database"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/pipeline"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/vectordb"
)

type Runtime struct {
	APIStore     Storage
	LocalStore   Storage
	APIVectors   vectordb.VectorStore
	LocalVectors vectordb.VectorStore
	Postgres     *database.PostgresStore
	APIStorage   bool
	APIVectorsOn bool
}

type resolvedPipeline struct {
	settings pipeline.Settings
	files    Storage
	vectors  vectordb.VectorStore
}

func (rt Runtime) resolve(r *http.Request) (resolvedPipeline, error) {
	settings, err := pipeline.FromRequest(r)
	if err != nil {
		return resolvedPipeline{}, err
	}

	out := resolvedPipeline{settings: settings}
	if settings.StorageMode == pipeline.ModeLocal {
		if rt.LocalStore == nil || rt.LocalVectors == nil {
			return resolvedPipeline{}, fmt.Errorf("local storage is not available")
		}
		out.files = rt.LocalStore
		out.vectors = rt.LocalVectors
		return out, nil
	}

	if rt.APIStore == nil || !rt.APIStorage {
		return resolvedPipeline{}, fmt.Errorf("API storage is not configured on the server")
	}
	if rt.APIVectors == nil || !rt.APIVectorsOn {
		return resolvedPipeline{}, fmt.Errorf("API vector storage is not configured on the server")
	}
	out.files = rt.APIStore
	out.vectors = rt.APIVectors
	return out, nil
}

func (rt Runtime) filesForPath(path string) (Storage, vectordb.VectorStore, error) {
	if pipeline.IsLocalPath(path) {
		if rt.LocalStore == nil || rt.LocalVectors == nil {
			return nil, nil, fmt.Errorf("local storage is not available")
		}
		return rt.LocalStore, rt.LocalVectors, nil
	}
	if rt.APIStore == nil || rt.APIVectors == nil {
		return nil, nil, fmt.Errorf("API storage is not configured on the server")
	}
	return rt.APIStore, rt.APIVectors, nil
}

func writePipelineError(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusBadRequest, map[string]interface{}{
		"Status":  http.StatusBadRequest,
		"Message": err.Error(),
	})
}
