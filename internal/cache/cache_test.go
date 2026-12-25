package cache

import (
	"bytes"
	"strings"
	"testing"
)

func TestTTSCacheRoundTripAndTakeIndex(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	pace := 1.0
	k1 := TTSCacheKey{
		ModelRole:    "preview",
		Endpoint:     "rest",
		Text:         "<happy> Hello world",
		LanguageCode: "en-IN",
		Speaker:      "aparna_en_companion",
		Pace:         &pace,
		Codec:        "wav",
		TakeIndex:    0,
	}
	k2 := k1
	k2.TakeIndex = 1

	hash1, err := ComputeTTSKey(k1)
	if err != nil {
		t.Fatalf("ComputeTTSKey k1: %v", err)
	}
	hash2, err := ComputeTTSKey(k2)
	if err != nil {
		t.Fatalf("ComputeTTSKey k2: %v", err)
	}
	if hash1 == hash2 {
		t.Fatalf("expected distinct keys for different TakeIndex, both were %s", hash1)
	}

	// Miss before write
	if _, _, _, hit, err := store.GetTTS(hash1); err != nil || hit {
		t.Fatalf("expected miss (hit=%v, err=%v)", hit, err)
	}

	audio := []byte("RIFFfakewavbytes")
	entry := TTSCacheEntry{
		RequestID:  "req_123",
		HTTPStatus: 200,
		LatencyMS:  420,
		Warnings:   []string{"tag_adjusted"},
		Codec:      "wav",
	}
	savedPath, err := store.PutTTS(hash1, "wav", entry, audio)
	if err != nil {
		t.Fatalf("PutTTS: %v", err)
	}
	if !strings.HasSuffix(savedPath, hash1+".wav") {
		t.Fatalf("unexpected savedPath: %s", savedPath)
	}

	gotMeta, gotAudio, gotPath, hit, err := store.GetTTS(hash1)
	if err != nil {
		t.Fatalf("GetTTS: %v", err)
	}
	if !hit {
		t.Fatalf("expected cache hit")
	}
	if gotPath != savedPath {
		t.Fatalf("path mismatch: got %q want %q", gotPath, savedPath)
	}
	if gotMeta.RequestID != "req_123" || gotMeta.HTTPStatus != 200 || len(gotMeta.Warnings) != 1 {
		t.Fatalf("unexpected metadata: %+v", gotMeta)
	}
	if !bytes.Equal(gotAudio, audio) {
		t.Fatalf("audio bytes mismatch")
	}
	if gotMeta.AudioSHA256 != HashBytes(audio) {
		t.Fatalf("sha mismatch: got %s want %s", gotMeta.AudioSHA256, HashBytes(audio))
	}
}

func TestSTTCacheRoundTrip(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	key := ComputeSTTKey(HashBytes([]byte("audio")), "saaras:v4", "verbatim", "en-IN")
	if _, hit, err := store.GetSTT(key); err != nil || hit {
		t.Fatalf("expected miss (hit=%v, err=%v)", hit, err)
	}

	entry := STTCacheEntry{
		RequestID:    "stt_456",
		HTTPStatus:   200,
		LatencyMS:    300,
		Transcript:   "hello world",
		LanguageCode: "en-IN",
	}
	if err := store.PutSTT(key, entry); err != nil {
		t.Fatalf("PutSTT: %v", err)
	}

	got, hit, err := store.GetSTT(key)
	if err != nil || !hit {
		t.Fatalf("expected hit (hit=%v, err=%v)", hit, err)
	}
	if got.Transcript != "hello world" || got.RequestID != "stt_456" {
		t.Fatalf("unexpected STT entry: %+v", got)
	}
}

func TestInvalidKeyAndExtensionRejected(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	traversalKeys := []string{
		"../etc/passwd",
		"../../secret",
		"NOTHEX",
		strings.Repeat("a", 63),
		strings.Repeat("A", 64),
	}
	for _, k := range traversalKeys {
		if _, _, _, _, err := store.GetTTS(k); err == nil {
			t.Errorf("GetTTS accepted invalid key %q", k)
		}
		if _, err := store.PutTTS(k, "wav", TTSCacheEntry{}, []byte("x")); err == nil {
			t.Errorf("PutTTS accepted invalid key %q", k)
		}
		if _, _, err := store.GetSTT(k); err == nil {
			t.Errorf("GetSTT accepted invalid key %q", k)
		}
		if err := store.PutSTT(k, STTCacheEntry{}); err == nil {
			t.Errorf("PutSTT accepted invalid key %q", k)
		}
	}

	validKey := strings.Repeat("a", 64)
	if _, err := store.PutTTS(validKey, "sh", TTSCacheEntry{}, []byte("x")); err == nil {
		t.Errorf("PutTTS accepted disallowed extension")
	}
	if _, err := store.PutTTS(validKey, "../wav", TTSCacheEntry{}, []byte("x")); err == nil {
		t.Errorf("PutTTS accepted traversal extension")
	}
}
