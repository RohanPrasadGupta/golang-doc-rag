package pipeline

import "testing"

func TestDefaultSettingsUseAPI(t *testing.T) {
	settings := DefaultSettings()
	if settings.EmbeddingMode != ModeAPI || settings.StorageMode != ModeAPI {
		t.Fatalf("defaults %#v", settings)
	}
}

func TestLocalSettingsFillDefaults(t *testing.T) {
	settings, err := Settings{EmbeddingMode: ModeLocal, StorageMode: ModeLocal}.Normalized()
	if err != nil {
		t.Fatal(err)
	}
	if settings.EmbeddingBaseURL != DefaultLocalEmbedURL {
		t.Fatalf("base URL %s", settings.EmbeddingBaseURL)
	}
	if settings.EmbeddingModel != DefaultLocalEmbedModel {
		t.Fatalf("model %s", settings.EmbeddingModel)
	}
}

func TestMatchesStorage(t *testing.T) {
	if !MatchesStorage("local://documents/abc", ModeLocal) {
		t.Fatal("expected local path")
	}
	if MatchesStorage("documents/abc", ModeLocal) {
		t.Fatal("api path should not match local mode")
	}
}
