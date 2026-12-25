package vectordb

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"

	"github.com/jackc/pgx/v5/pgxpool"
)

type LocalStore struct {
	pool *pgxpool.Pool
}

func NewLocalStore(ctx context.Context, pool *pgxpool.Pool) (*LocalStore, error) {
	_, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS local_vectors (
			id TEXT PRIMARY KEY,
			namespace TEXT NOT NULL,
			document_id TEXT NOT NULL,
			chunk_index INT NOT NULL,
			text TEXT NOT NULL,
			embedding JSONB NOT NULL
		)`)
	if err != nil {
		return nil, fmt.Errorf("ensure local_vectors table: %w", err)
	}
	_, err = pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS local_vectors_lookup ON local_vectors (namespace, document_id)`)
	if err != nil {
		return nil, fmt.Errorf("ensure local_vectors index: %w", err)
	}
	return &LocalStore{pool: pool}, nil
}

func (s *LocalStore) Upsert(ctx context.Context, namespace, documentID string, chunks []string, embeddings [][]float64) error {
	if len(chunks) != len(embeddings) {
		return fmt.Errorf("chunk/embedding count mismatch: %d chunks, %d embeddings", len(chunks), len(embeddings))
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `DELETE FROM local_vectors WHERE namespace = $1 AND document_id = $2`, namespace, documentID); err != nil {
		return err
	}
	for i, chunk := range chunks {
		encoded, err := json.Marshal(embeddings[i])
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO local_vectors (id, namespace, document_id, chunk_index, text, embedding)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			fmt.Sprintf("%s-%d", documentID, i), namespace, documentID, i, chunk, encoded)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *LocalStore) Query(ctx context.Context, namespace string, queryEmbedding []float64, topK uint32, documentID string) ([]Match, error) {
	query := `SELECT id, document_id, text, embedding FROM local_vectors WHERE namespace = $1`
	args := []any{namespace}
	if documentID != "" {
		query += ` AND document_id = $2`
		args = append(args, documentID)
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	matches := make([]Match, 0)
	for rows.Next() {
		var match Match
		var raw []byte
		if err := rows.Scan(&match.ID, &match.DocumentID, &match.Text, &raw); err != nil {
			return nil, err
		}
		var embedding []float64
		if err := json.Unmarshal(raw, &embedding); err != nil {
			return nil, err
		}
		match.Score = float32(cosineSimilarity(queryEmbedding, embedding))
		matches = append(matches, match)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].Score > matches[j].Score })
	if topK > 0 && uint32(len(matches)) > topK {
		matches = matches[:topK]
	}
	return matches, nil
}

func (s *LocalStore) Delete(ctx context.Context, namespace, documentID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM local_vectors WHERE namespace = $1 AND document_id = $2`, namespace, documentID)
	return err
}

func (s *LocalStore) Usage(ctx context.Context) (int, int64, error) {
	var count int
	var bytes int64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*), COALESCE(SUM(pg_column_size(text) + pg_column_size(embedding)), 0)
		FROM local_vectors`).Scan(&count, &bytes)
	if err != nil {
		return 0, 0, err
	}
	return count, bytes, nil
}

func (s *LocalStore) ClearAll(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM local_vectors`)
	return err
}

func cosineSimilarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, magA, magB float64
	for i := range a {
		dot += a[i] * b[i]
		magA += a[i] * a[i]
		magB += b[i] * b[i]
	}
	if magA == 0 || magB == 0 {
		return 0
	}
	return dot / (math.Sqrt(magA) * math.Sqrt(magB))
}
