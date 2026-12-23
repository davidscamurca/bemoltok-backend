package profile

import (
	"math"
	"strings"

	"github.com/bemol/bmltok-api/internal/catalog"
)

// ComputeCategoryCentroid computes the L2-normalized mean embedding for products
// belonging to the requested categories (cold-start onboarding).
func ComputeCategoryCentroid(idx *catalog.Index, categories []string) []float32 {
	if idx == nil || idx.Dims <= 0 || len(categories) == 0 {
		return nil
	}

	catSet := make(map[string]struct{}, len(categories))
	for _, c := range categories {
		if norm := strings.ToLower(strings.TrimSpace(c)); norm != "" {
			catSet[norm] = struct{}{}
		}
	}
	if len(catSet) == 0 {
		return nil
	}

	centroid := make([]float32, idx.Dims)
	var matched int
	for i, pid := range idx.ProductIDs {
		pm := idx.Meta[pid]
		if _, ok := catSet[strings.ToLower(strings.TrimSpace(pm.Category))]; !ok {
			continue
		}
		w := float32(1.0)
		if i < len(idx.ProductPop) && idx.ProductPop[i] > 0 {
			w += idx.ProductPop[i]
		}
		off := i * idx.Dims
		if off+idx.Dims > len(idx.ProductEmb) {
			continue
		}
		for d := 0; d < idx.Dims; d++ {
			centroid[d] += w * idx.ProductEmb[off+d]
		}
		matched++
	}
	if matched == 0 {
		return nil
	}

	var normSq float64
	for _, v := range centroid {
		normSq += float64(v) * float64(v)
	}
	if normSq <= 1e-12 {
		return nil
	}
	inv := float32(1.0 / math.Sqrt(normSq))
	for d := range centroid {
		centroid[d] *= inv
	}
	return centroid
}
