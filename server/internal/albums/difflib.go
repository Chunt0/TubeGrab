package albums

// ratio is Python's difflib.SequenceMatcher(None, a, b).ratio(): 2·M / T, M the
// characters in the matching blocks Ratcliff/Obershelp finds (with difflib's
// "autojunk" for sequences of 200 and more). Ported exactly: track matching
// thresholds were tuned on its numbers.
func ratio(a, b string) float64 {
	ar, br := []rune(a), []rune(b)
	if len(ar)+len(br) == 0 {
		return 1
	}
	m := matcher{a: ar, b: br, b2j: map[rune][]int{}}
	for j, r := range br {
		m.b2j[r] = append(m.b2j[r], j)
	}
	if n := len(br); n >= 200 { // autojunk: drop "popular" elements
		ntest := n/100 + 1
		for r, idx := range m.b2j {
			if len(idx) > ntest {
				delete(m.b2j, r)
			}
		}
	}
	matches := 0
	queue := [][4]int{{0, len(ar), 0, len(br)}}
	for len(queue) > 0 {
		q := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		i, j, k := m.longest(q[0], q[1], q[2], q[3])
		if k > 0 {
			matches += k
			if q[0] < i && q[2] < j {
				queue = append(queue, [4]int{q[0], i, q[2], j})
			}
			if i+k < q[1] && j+k < q[3] {
				queue = append(queue, [4]int{i + k, q[1], j + k, q[3]})
			}
		}
	}
	return 2 * float64(matches) / float64(len(ar)+len(br))
}

type matcher struct {
	a, b []rune
	b2j  map[rune][]int
}

// longest is find_longest_match (no junk function: only autojunk's popular
// elements are missing from b2j, and the matches are extended over them).
func (m *matcher) longest(alo, ahi, blo, bhi int) (int, int, int) {
	besti, bestj, bestsize := alo, blo, 0
	j2len := map[int]int{}
	for i := alo; i < ahi; i++ {
		newj2len := map[int]int{}
		for _, j := range m.b2j[m.a[i]] {
			if j < blo {
				continue
			}
			if j >= bhi {
				break
			}
			k := j2len[j-1] + 1
			newj2len[j] = k
			if k > bestsize {
				besti, bestj, bestsize = i-k+1, j-k+1, k
			}
		}
		j2len = newj2len
	}
	for besti > alo && bestj > blo && m.a[besti-1] == m.b[bestj-1] {
		besti, bestj, bestsize = besti-1, bestj-1, bestsize+1
	}
	for besti+bestsize < ahi && bestj+bestsize < bhi && m.a[besti+bestsize] == m.b[bestj+bestsize] {
		bestsize++
	}
	return besti, bestj, bestsize
}
