package meta

import "testing"

// Expected values are Python 3.12's sum() of the same lists.
func TestSumIsPythons(t *testing.T) {
	for _, c := range []struct {
		xs   []float64
		want float64
	}{
		{[]float64{0.1, 0.2, 0.3}, 0.6},                          // a plain loop: 0.6000000000000001
		{[]float64{1e16, 1, -1e16}, 1},                           // a plain loop: 0
		{[]float64{245.33, 301.2, 199.07, 312.4, 288.1}, 1346.1}, // album lengths
		{[]float64{}, 0},
	} {
		if got := Sum(c.xs); got != c.want {
			t.Errorf("Sum(%v) = %v, want %v", c.xs, got, c.want)
		}
	}
}
