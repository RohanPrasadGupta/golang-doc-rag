package vectordb

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/pinecone-io/go-pinecone/v3/pinecone"
	"google.golang.org/protobuf/types/known/structpb"
)

type PineconeStore struct {
	client      *pinecone.Client
	index       *pinecone.IndexConnection
	resumeIndex *pinecone.IndexConnection
}

type Match struct {
	ID         string  `json:"id"`
	Score      float32 `json:"score"`
	Text       string  `json:"text"`
	DocumentID string  `json:"document_id"`
}

func NewPinecone(ctx context.Context) (*PineconeStore, error) {
	pineAPIKey := os.Getenv("PINECONE_API_KEY")
	if pineAPIKey == "" {
		return nil, fmt.Errorf("PINECONE_API_KEY is not set")
	}

	pineHost := os.Getenv("PINECONE_HOST")
	if pineHost == "" {
		return nil, fmt.Errorf("PINECONE_HOST is not set")
	}

	client, err := pinecone.NewClient(pinecone.NewClientParams{
		ApiKey: pineAPIKey,
	})
	if err != nil {
		return nil, fmt.Errorf("create Pinecone client: %w", err)
	}

	index, err := client.Index(pinecone.NewIndexConnParams{Host: pineHost})
	if err != nil {
		return nil, fmt.Errorf("connect to Pinecone index: %w", err)
	}

	resumeIndex, err := client.Index(pinecone.NewIndexConnParams{Host: pineHost, Namespace: "resumes"})
	if err != nil {
		return nil, fmt.Errorf("connect to Pinecone resumes namespace: %w", err)
	}

	stats, err := index.DescribeIndexStats(ctx)
	if err != nil {
		return nil, fmt.Errorf("verify index connection: %w", err)
	}
	log.Printf("connected to Pinecone: %d vectors in index", stats.TotalVectorCount)

	return &PineconeStore{client: client, index: index, resumeIndex: resumeIndex}, nil
}

const upsertBatchSize = 100

func (p *PineconeStore) Upsert(
	ctx context.Context,
	documentID string,
	chunks []string,
	embeddings [][]float64,
) error {
	return upsertToIndex(ctx, p.index, documentID, chunks, embeddings)
}

func upsertToIndex(
	ctx context.Context,
	idx *pinecone.IndexConnection,
	documentID string,
	chunks []string,
	embeddings [][]float64,
) error {
	if len(chunks) != len(embeddings) {
		return fmt.Errorf(
			"chunk/embedding count mismatch: %d chunks, %d embeddings",
			len(chunks), len(embeddings),
		)
	}

	var totalUpserted uint32

	for start := 0; start < len(embeddings); start += upsertBatchSize {
		end := start + upsertBatchSize
		if end > len(embeddings) {
			end = len(embeddings)
		}

		vectors := make([]*pinecone.Vector, 0, end-start)
		for i := start; i < end; i++ {
			values := make([]float32, len(embeddings[i]))
			for j, v := range embeddings[i] {
				values[j] = float32(v)
			}

			metadata, err := structpb.NewStruct(map[string]interface{}{
				"text":        chunks[i],
				"document_id": documentID,
			})
			if err != nil {
				return fmt.Errorf("build metadata for chunk %d: %w", i, err)
			}

			vectors = append(vectors, &pinecone.Vector{
				Id:       fmt.Sprintf("%s-%d", documentID, i),
				Values:   &values,
				Metadata: metadata,
			})
		}

		count, err := idx.UpsertVectors(ctx, vectors)
		if err != nil {
			return fmt.Errorf("upsert vectors: %w", err)
		}
		totalUpserted += count
	}

	log.Printf("upserted %d vectors for document %s", totalUpserted, documentID)
	return nil
}

func (p *PineconeStore) Query(
	ctx context.Context,
	queryEmbedding []float64,
	topK uint32,
	documentID string,
) ([]Match, error) {
	values := make([]float32, len(queryEmbedding))

	for i, v := range queryEmbedding {
		values[i] = float32(v)
	}

	req := &pinecone.QueryByVectorValuesRequest{
		Vector:          values,
		TopK:            topK,
		IncludeMetadata: true,
	}

	if documentID != "" {
		filter, err := structpb.NewStruct(map[string]interface{}{
			"document_id": documentID,
		})
		if err != nil {
			return nil, fmt.Errorf("build filter: %w", err)
		}
		req.MetadataFilter = filter
	}

	res, err := p.index.QueryByVectorValues(ctx, req)

	if err != nil {
		return nil, fmt.Errorf("query pinecone: %w", err)
	}
	matches := make([]Match, 0, len(res.Matches))

	for _, m := range res.Matches {

		match := Match{
			ID:    m.Vector.Id,
			Score: m.Score,
		}
		if m.Vector.Metadata != nil {
			fields := m.Vector.Metadata.GetFields()
			if textField, ok := fields["text"]; ok {
				match.Text = textField.GetStringValue()
			}
			if docField, ok := fields["document_id"]; ok {
				match.DocumentID = docField.GetStringValue()
			}
		}
		matches = append(matches, match)
	}
	return matches, nil
}

func (p *PineconeStore) DeleteByDocumentIDPineCone(ctx context.Context, documentID string) error {
	filter, err := structpb.NewStruct(map[string]interface{}{
		"document_id": documentID,
	})
	if err != nil {
		return fmt.Errorf("build delete filter: %w", err)
	}

	err = p.index.DeleteVectorsByFilter(ctx, filter)
	if err != nil {
		return fmt.Errorf("delete vectors by filter: %w", err)
	}
	return nil
}

func (p *PineconeStore) UpsertResumeAnalysis(
	ctx context.Context,
	documentID string,
	chunks []string,
	embeddings [][]float64,
) error {
	return upsertToIndex(ctx, p.resumeIndex, documentID, chunks, embeddings)
}

func (p *PineconeStore) DeleteResumeByIDPineCone(ctx context.Context, documentID string) error {
	filter, err := structpb.NewStruct(map[string]interface{}{
		"document_id": documentID,
	})
	if err != nil {
		return fmt.Errorf("build delete filter: %w", err)
	}

	if err := p.resumeIndex.DeleteVectorsByFilter(ctx, filter); err != nil {
		return fmt.Errorf("delete resume vectors by filter: %w", err)
	}
	return nil
}
