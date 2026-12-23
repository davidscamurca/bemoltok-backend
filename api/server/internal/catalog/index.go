package catalog

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"sync"
	"unsafe"
)

// Meta describes the binary embedding index dimensions and baseline hybrid weight.
type Meta struct {
	Dims        int     `json:"dims"`
	NClients    int     `json:"n_clients"`
	NProducts   int     `json:"n_products"`
	HybridAlpha float32 `json:"hybrid_alpha"`
}

// ProductMeta holds per-product metadata returned with recommendations.
// Supports both the legacy format (map[string]string) and the new format
// (map[string]ProductMeta) produced by export.py.
type ProductMeta struct {
	Name     string   `json:"name"`
	Category string   `json:"category"`
	Price    *float64 `json:"price,omitempty"`
}

// Index is the in-memory recommendation index loaded from disk artifacts.
// Hot-swappable via IndexStore.Swap.
type Index struct {
	ClientMap  map[string]int
	ProductMap map[string]int
	ClientEmb  []float32
	ProductEmb []float32
	ProductPop []float32 // normalized popularity from historical sales
	ClientIDs  []string
	ProductIDs []string
	Meta       map[string]ProductMeta
	Dims       int
	Alpha      float32
}

// IndexStore encapsulates concurrent access to the hot-swappable *Index.
type IndexStore struct {
	mu  sync.RWMutex
	idx *Index
}

// NewIndexStore returns an IndexStore initialized with idx.
func NewIndexStore(idx *Index) *IndexStore {
	return &IndexStore{idx: idx}
}

// Get returns the current immutable *Index pointer.
func (s *IndexStore) Get() *Index {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	idx := s.idx
	s.mu.RUnlock()
	return idx
}

// Swap atomically replaces the current *Index pointer.
func (s *IndexStore) Swap(idx *Index) {
	s.mu.Lock()
	s.idx = idx
	s.mu.Unlock()
}

// HasClient reports whether clientID exists in the current index.
func (s *IndexStore) HasClient(clientID string) bool {
	idx := s.Get()
	if idx == nil {
		return false
	}
	_, ok := idx.ClientMap[clientID]
	return ok
}

func loadEmbeddings(path string, n, dims int) ([]float32, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	expected := n * dims * 4
	if len(data) != expected {
		return nil, fmt.Errorf("%s: expected %d bytes, got %d", path, expected, len(data))
	}
	embs := make([]float32, n*dims)
	dst := unsafe.Slice((*byte)(unsafe.Pointer(&embs[0])), len(data))
	copy(dst, data)
	return embs, nil
}

func loadIDs(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var ids []string
	if err := json.Unmarshal(data, &ids); err != nil {
		var intIDs []int64
		if err2 := json.Unmarshal(data, &intIDs); err2 != nil {
			return nil, fmt.Errorf("parsing %s: %w", path, err)
		}
		ids = make([]string, len(intIDs))
		for i, v := range intIDs {
			ids[i] = strconv.FormatInt(v, 10)
		}
	}
	return ids, nil
}

// loadProductMeta reads product_meta.json. Supports both formats:
//   - Legacy: map[string]string  → only name, no category/price
//   - New:    map[string]ProductMeta → name + category + price
func loadProductMeta(path string) (map[string]ProductMeta, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}

	// Peek at the first value to detect format.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}

	result := make(map[string]ProductMeta, len(raw))
	for pid, v := range raw {
		var pm ProductMeta
		if err := json.Unmarshal(v, &pm); err == nil && (pm.Name != "" || pm.Category != "") {
			// New format: {"name":..., "category":..., "price":...}
			result[pid] = pm
		} else {
			// Legacy format: bare string
			var name string
			if err2 := json.Unmarshal(v, &name); err2 == nil {
				result[pid] = ProductMeta{Name: name}
			}
		}
	}
	return result, nil
}

// LoadIndex loads the recommendation index artifacts from dir.
func LoadIndex(dir string) (*Index, error) {
	metaData, err := os.ReadFile(dir + "/meta.json")
	if err != nil {
		return nil, err
	}
	var meta Meta
	if err := json.Unmarshal(metaData, &meta); err != nil {
		return nil, err
	}

	clientIDs, err := loadIDs(dir + "/client_ids.json")
	if err != nil {
		return nil, err
	}
	productIDs, err := loadIDs(dir + "/product_ids.json")
	if err != nil {
		return nil, err
	}

	clientEmb, err := loadEmbeddings(dir+"/client_embeddings.bin", meta.NClients, meta.Dims)
	if err != nil {
		return nil, err
	}
	productEmb, err := loadEmbeddings(dir+"/product_embeddings.bin", meta.NProducts, meta.Dims)
	if err != nil {
		return nil, err
	}

	clientMap := make(map[string]int, len(clientIDs))
	for i, id := range clientIDs {
		clientMap[id] = i
	}
	productMap := make(map[string]int, len(productIDs))
	for i, id := range productIDs {
		productMap[id] = i
	}

	productMeta := make(map[string]ProductMeta)
	if pm, err := loadProductMeta(dir + "/product_meta.json"); err == nil {
		productMeta = pm
		log.Printf("Product meta loaded: %d products", len(productMeta))
	} else {
		log.Printf("Warning: could not load product_meta.json: %v", err)
	}

	productPop := make([]float32, meta.NProducts)
	popPath := dir + "/product_popularity.bin"
	if popData, err := os.ReadFile(popPath); err == nil {
		dst := unsafe.Slice((*byte)(unsafe.Pointer(&productPop[0])), meta.NProducts*4)
		copy(dst, popData)
		log.Printf("Product popularity loaded: %d products", len(productPop))
	} else {
		log.Printf("No product_popularity.bin found, using zeros")
	}

	alpha := meta.HybridAlpha
	if alpha <= 0 || alpha > 1 {
		alpha = 0.7
	}

	log.Printf("Index loaded: %d clients, %d products, dims=%d, alpha=%.2f",
		meta.NClients, meta.NProducts, meta.Dims, alpha)

	return &Index{
		ClientMap:  clientMap,
		ProductMap: productMap,
		ClientEmb:  clientEmb,
		ProductEmb: productEmb,
		ProductPop: productPop,
		ClientIDs:  clientIDs,
		ProductIDs: productIDs,
		Meta:       productMeta,
		Dims:       meta.Dims,
		Alpha:      alpha,
	}, nil
}
