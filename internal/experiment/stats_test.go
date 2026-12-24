package experiment

import (
	"math"
	"math/rand/v2"
	"testing"
)

func near(a, b, tolerance float64) bool { return math.Abs(a-b) <= tolerance }

func conversions(units, converted int64) Arm {
	return Arm{Units: units, Converted: converted, Sum: float64(converted), SumSq: float64(converted)}
}

func TestChiSquareTailMatchesCriticalValues(t *testing.T) {
	critical := []float64{3.841, 5.991, 7.815, 9.488, 11.070, 12.592, 14.067, 15.507, 16.919}
	strict := []float64{10.828, 13.816, 16.266, 18.467, 20.515, 22.458, 24.322, 26.124, 27.877}
	for i := range critical {
		if p := chiSquareTail(critical[i], i+1); !near(p, 0.05, 1e-4) {
			t.Errorf("df %d at 5%%: %v", i+1, p)
		}
		if p := chiSquareTail(strict[i], i+1); !near(p, 0.001, 1e-5) {
			t.Errorf("df %d at 0.1%%: %v", i+1, p)
		}
	}
	if chiSquareTail(0, 3) != 1 {
		t.Error("zero statistic must give 1")
	}
}

func TestSampleRatio(t *testing.T) {
	for _, c := range []struct {
		name    string
		units   []int64
		weights []int
		low     float64
		high    float64
	}{
		{"exact", []int64{500, 500}, []int{500, 500}, 1, 1},
		{"unequal weights", []int64{900, 100}, []int{900, 100}, 1, 1},
		{"small difference", []int64{5050, 4950}, []int{500, 500}, 0.3, 0.33},
		{"broken split", []int64{5300, 4700}, []int{500, 500}, 0, 1e-6},
		{"no units", []int64{0, 0}, []int{500, 500}, 1, 1},
		{"unused variant", []int64{500, 500, 0}, []int{500, 500, 0}, 1, 1},
		{"units in an unused variant", []int64{500, 500, 1}, []int{500, 500, 0}, 0, 0},
		{"length mismatch", []int64{1}, []int{500, 500}, 0, 0},
	} {
		if p := SampleRatio(c.units, c.weights); p < c.low || p > c.high {
			t.Errorf("%s: p = %v, want %v to %v", c.name, p, c.low, c.high)
		}
	}
}

func TestSequentialWidth(t *testing.T) {
	for n, want := range map[float64]float64{5000: 1.55, 40000: 1.64} {
		if got := sequentialWidth(n, 0.05) / 1.959964; !near(got, want, 0.006) {
			t.Errorf("width at %v = %.3f of a z interval, want %.2f", n, got, want)
		}
	}
	if sequentialWidth(5000, 0.01) <= sequentialWidth(5000, 0.05) {
		t.Error("a smaller alpha must give a wider interval")
	}
}

func TestCompare(t *testing.T) {
	got, ok := Compare(conversions(10000, 500), conversions(10000, 700), DefaultAlpha)
	if !ok || !near(got.Diff, 0.02, 1e-9) || !got.Significant || got.Low <= 0 || got.Relative == nil || !near(*got.Relative, 0.4, 1e-9) {
		t.Fatalf("clear win = %+v, %v", got, ok)
	}
	back, _ := Compare(conversions(10000, 700), conversions(10000, 500), DefaultAlpha)
	if !back.Significant || !near(back.Low, -got.High, 1e-12) || !near(back.High, -got.Low, 1e-12) {
		t.Fatalf("not symmetric: %+v and %+v", got, back)
	}
	if same, ok := Compare(conversions(1000, 50), conversions(1000, 51), DefaultAlpha); !ok || same.Significant {
		t.Fatalf("noise = %+v, %v", same, ok)
	}
	if zero, ok := Compare(conversions(1000, 0), conversions(1000, 50), DefaultAlpha); !ok || zero.Relative != nil {
		t.Fatalf("zero control = %+v, %v", zero, ok)
	}
	for name, arms := range map[string][2]Arm{
		"few control units":   {conversions(99, 5), conversions(1000, 50)},
		"few treatment units": {conversions(1000, 50), conversions(99, 5)},
		"no variance":         {conversions(1000, 0), conversions(1000, 0)},
		"empty":               {},
		"overflow":            {{Units: 1000, Sum: math.MaxFloat64, SumSq: math.Inf(1)}, conversions(1000, 50)},
	} {
		if c, ok := Compare(arms[0], arms[1], DefaultAlpha); ok {
			t.Errorf("%s gave %+v", name, c)
		}
	}
	for _, alpha := range []float64{0, 1, -1, math.NaN()} {
		if _, ok := Compare(conversions(1000, 50), conversions(1000, 90), alpha); ok {
			t.Errorf("alpha %v accepted", alpha)
		}
	}
}

func TestRepeatedLooksKeepTheErrorRate(t *testing.T) {
	const runs, looks, step = 500, 40, 500
	r := rand.New(rand.NewPCG(11, 7))
	wrong, found := 0, 0
	for _, lift := range []float64{0, 0.02} {
		for range runs {
			var arms [2]Arm
			for range looks {
				for range step {
					k := r.IntN(2)
					arms[k].Units++
					if r.Float64() < 0.05+lift*float64(k) {
						arms[k].Sum++
						arms[k].SumSq++
					}
				}
				if c, ok := Compare(arms[0], arms[1], DefaultAlpha); ok && c.Significant {
					if lift == 0 {
						wrong++
					} else {
						found++
					}
					break
				}
			}
		}
	}
	if wrong > runs*5/100 {
		t.Errorf("%d of %d experiments without a difference had a winner", wrong, runs)
	}
	if found < runs*95/100 {
		t.Errorf("only %d of %d real differences were found", found, runs)
	}
}
