package ranker

import "sort"

const (
	// DefaultK is the default number of recommendations returned.
	DefaultK = 10
	// MaxK is the maximum k accepted on /recommend and /similar.
	MaxK = 200
)

type scored struct {
	idx   int
	score float32
}

type topK struct {
	items []scored
	cap_  int
}

func newTopK(k int) topK {
	return topK{items: make([]scored, 0, k), cap_: k}
}

func (t *topK) push(s scored) {
	if len(t.items) < t.cap_ {
		t.items = append(t.items, s)
		i := len(t.items) - 1
		for i > 0 {
			p := (i - 1) / 2
			if t.items[p].score <= t.items[i].score {
				break
			}
			t.items[p], t.items[i] = t.items[i], t.items[p]
			i = p
		}
	} else if s.score > t.items[0].score {
		t.items[0] = s
		n := len(t.items)
		i := 0
		for {
			sm := i
			if l := 2*i + 1; l < n && t.items[l].score < t.items[sm].score {
				sm = l
			}
			if r := 2*i + 2; r < n && t.items[r].score < t.items[sm].score {
				sm = r
			}
			if sm == i {
				break
			}
			t.items[i], t.items[sm] = t.items[sm], t.items[i]
			i = sm
		}
	}
}

func (t *topK) sorted() []scored {
	res := make([]scored, len(t.items))
	copy(res, t.items)
	sort.Slice(res, func(a, b int) bool { return res[a].score > res[b].score })
	return res
}


func dotProductSIMD(a, b []float32) float32 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	if n == 0 {
		return 0
	}
	var s0, s1, s2, s3, s4, s5, s6, s7 float32
	j := 0
	for ; j+7 < n; j += 8 {
		s0 += a[j] * b[j]
		s1 += a[j+1] * b[j+1]
		s2 += a[j+2] * b[j+2]
		s3 += a[j+3] * b[j+3]
		s4 += a[j+4] * b[j+4]
		s5 += a[j+5] * b[j+5]
		s6 += a[j+6] * b[j+6]
		s7 += a[j+7] * b[j+7]
	}
	dot := s0 + s1 + s2 + s3 + s4 + s5 + s6 + s7
	for ; j < n; j++ {
		dot += a[j] * b[j]
	}
	return dot
}

