package vectordb

import "context"

const (
	NamespaceDocuments = "documents"
	NamespaceResumes   = "resumes"
)

type VectorStore interface {
	Upsert(ctx context.Context, namespace, documentID string, chunks []string, embeddings [][]float64) error
	Query(ctx context.Context, namespace string, queryEmbedding []float64, topK uint32, documentID string) ([]Match, error)
	Delete(ctx context.Context, namespace, documentID string) error
}

type PineconeAdapter struct {
	store *PineconeStore
}

func NewPineconeAdapter(store *PineconeStore) *PineconeAdapter {
	return &PineconeAdapter{store: store}
}

func (p *PineconeAdapter) Upsert(ctx context.Context, namespace, documentID string, chunks []string, embeddings [][]float64) error {
	if namespace == NamespaceResumes {
		return p.store.UpsertResumeAnalysis(ctx, documentID, chunks, embeddings)
	}
	return p.store.Upsert(ctx, documentID, chunks, embeddings)
}

func (p *PineconeAdapter) Query(ctx context.Context, namespace string, queryEmbedding []float64, topK uint32, documentID string) ([]Match, error) {
	if namespace == NamespaceResumes {
		return nil, nil
	}
	return p.store.Query(ctx, queryEmbedding, topK, documentID)
}

func (p *PineconeAdapter) Delete(ctx context.Context, namespace, documentID string) error {
	if namespace == NamespaceResumes {
		return p.store.DeleteResumeByIDPineCone(ctx, documentID)
	}
	return p.store.DeleteByDocumentIDPineCone(ctx, documentID)
}
