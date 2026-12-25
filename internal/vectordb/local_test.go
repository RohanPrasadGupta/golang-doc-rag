package vectordb

import "testing"

func TestCosineSimilarity(t *testing.T) {
	if cosineSimilarity([]float64{1, 0}, []float64{1, 0}) < 0.99 {
		t.Fatal("identical vectors should score near 1")
	}
	if cosineSimilarity([]float64{1, 0}, []float64{0, 1}) > 0.01 {
		t.Fatal("orthogonal vectors should score near 0")
	}
}
