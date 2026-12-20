package catalog

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func writeFloat32Bin(t *testing.T, path string, vals []float32) {
	t.Helper()
	var buf bytes.Buffer
	if err := binary.Write(&buf, binary.LittleEndian, vals); err != nil {
		t.Fatalf("binary write %s: %v", path, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeTestArtifacts(t *testing.T, dir string, legacy bool) {
	t.Helper()
	meta := Meta{NClients: 2, NProducts: 3, Dims: 4, HybridAlpha: 0.7}
	if legacy {
		meta.HybridAlpha = 0 // forces default 0.7
	}
	metaBytes, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), metaBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	if legacy {
		_ = os.WriteFile(filepath.Join(dir, "client_ids.json"), []byte(`[101,102]`), 0o600)
	} else {
		_ = os.WriteFile(filepath.Join(dir, "client_ids.json"), []byte(`["C1","C2"]`), 0o600)
	}
	_ = os.WriteFile(filepath.Join(dir, "product_ids.json"), []byte(`["P1","P2","P3"]`), 0o600)

	writeFloat32Bin(t, filepath.Join(dir, "client_embeddings.bin"), []float32{
		1, 0, 0, 0,
		0, 1, 0, 0,
	})
	writeFloat32Bin(t, filepath.Join(dir, "product_embeddings.bin"), []float32{
		1.0, 0.0, 0.0, 0.0,
		0.6, 0.8, 0.0, 0.0,
		0.2, 0.1, 0.9, 0.0,
	})

	if legacy {
		pm := map[string]string{
			"P1": "Produto Um",
			"P2": "Produto Dois",
			"P3": "Produto Tres",
		}
		b, _ := json.Marshal(pm)
		_ = os.WriteFile(filepath.Join(dir, "product_meta.json"), b, 0o600)
	} else {
		p1, p2, p3 := 100.0, 200.0, 300.0
		pm := map[string]ProductMeta{
			"P1": {Name: "Produto Um", Category: "126", Price: &p1},
			"P2": {Name: "Produto Dois", Category: "130", Price: &p2},
			"P3": {Name: "Produto Tres", Category: "114", Price: &p3},
		}
		b, _ := json.Marshal(pm)
		_ = os.WriteFile(filepath.Join(dir, "product_meta.json"), b, 0o600)
		writeFloat32Bin(t, filepath.Join(dir, "product_popularity.bin"), []float32{0.1, 0.5, 0.9})
	}
}

func TestLoadIndexNewAndLegacyFormats(t *testing.T) {
	t.Run("new format", func(t *testing.T) {
		dir := t.TempDir()
		writeTestArtifacts(t, dir, false)

		idx, err := LoadIndex(dir)
		if err != nil {
			t.Fatalf("LoadIndex new: %v", err)
		}
		if idx.Dims != 4 || len(idx.ClientIDs) != 2 || len(idx.ProductIDs) != 3 {
			t.Fatalf("unexpected dimensions: dims=%d clients=%d products=%d", idx.Dims, len(idx.ClientIDs), len(idx.ProductIDs))
		}
		if math.Abs(float64(idx.Alpha)-0.7) > 1e-6 {
			t.Fatalf("alpha=%v, want 0.7", idx.Alpha)
		}
		if idx.Meta["P1"].Category != "126" || idx.Meta["P1"].Price == nil || *idx.Meta["P1"].Price != 100.0 {
			t.Fatalf("unexpected P1 meta: %+v", idx.Meta["P1"])
		}
		if math.Abs(float64(idx.ProductPop[2])-0.9) > 1e-6 {
			t.Fatalf("pop[2]=%v, want 0.9", idx.ProductPop[2])
		}

		store := NewIndexStore(idx)
		if !store.HasClient("C1") || store.HasClient("NOPE") {
			t.Fatal("unexpected IndexStore.HasClient results")
		}
	})

	t.Run("legacy format", func(t *testing.T) {
		dir := t.TempDir()
		writeTestArtifacts(t, dir, true)

		idx, err := LoadIndex(dir)
		if err != nil {
			t.Fatalf("LoadIndex legacy: %v", err)
		}
		if idx.ClientIDs[0] != "101" || idx.ClientIDs[1] != "102" {
			t.Fatalf("legacy clientIDs=%v, want [101 102]", idx.ClientIDs)
		}
		if idx.Meta["P1"].Name != "Produto Um" || idx.Meta["P1"].Category != "" {
			t.Fatalf("unexpected legacy P1 meta: %+v", idx.Meta["P1"])
		}
		if math.Abs(float64(idx.Alpha)-0.7) > 1e-6 {
			t.Fatalf("alpha fallback=%v, want 0.7", idx.Alpha)
		}
		for i, p := range idx.ProductPop {
			if p != 0 {
				t.Fatalf("expected zero popularity when file missing, got pop[%d]=%v", i, p)
			}
		}
	})

	t.Run("missing meta.json", func(t *testing.T) {
		if _, err := LoadIndex(t.TempDir()); err == nil {
			t.Fatal("expected error when meta.json is missing")
		}
	})

	t.Run("mismatched embeddings byte length", func(t *testing.T) {
		dir := t.TempDir()
		writeTestArtifacts(t, dir, false)
		if err := os.WriteFile(filepath.Join(dir, "product_embeddings.bin"), []byte{1, 2, 3}, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadIndex(dir); err == nil {
			t.Fatal("expected error for mismatched embedding size")
		}
	})
}
