package experiment

import "math"

const (
	DefaultAlpha   = 0.05
	MinUnits       = 100
	sampleTarget   = 5000
	MinSampleRatio = 0.001
)

type Arm struct {
	Units     int64   `json:"units"`
	Converted int64   `json:"converted"`
	Sum       float64 `json:"sum"`
	SumSq     float64 `json:"-"`
}

type Comparison struct {
	Diff        float64  `json:"diff"`
	Low         float64  `json:"low"`
	High        float64  `json:"high"`
	Relative    *float64 `json:"relative,omitempty"`
	Significant bool     `json:"significant"`
}

func (a Arm) Mean() float64 {
	if a.Units == 0 {
		return 0
	}
	return a.Sum / float64(a.Units)
}

func (a Arm) variance() float64 {
	if a.Units < 2 {
		return 0
	}
	n := float64(a.Units)
	return math.Max(0, (a.SumSq-a.Sum*a.Sum/n)/(n-1))
}

func Compare(control, treatment Arm, alpha float64) (Comparison, bool) {
	if control.Units < MinUnits || treatment.Units < MinUnits || !(alpha > 0 && alpha < 1) {
		return Comparison{}, false
	}
	se := math.Sqrt(control.variance()/float64(control.Units) + treatment.variance()/float64(treatment.Units))
	if !(se > 0) || math.IsInf(se, 0) {
		return Comparison{}, false
	}
	half := se * sequentialWidth(float64(control.Units+treatment.Units), alpha)
	diff := treatment.Mean() - control.Mean()
	out := Comparison{Diff: diff, Low: diff - half, High: diff + half}
	out.Significant = out.Low > 0 || out.High < 0
	if base := control.Mean(); base != 0 {
		relative := diff / math.Abs(base)
		out.Relative = &relative
	}
	return out, true
}

func sequentialWidth(n, alpha float64) float64 {
	l := -2 * math.Log(alpha)
	rho := (l + math.Log(l+1)) / sampleTarget
	x := n*rho + 1
	return math.Sqrt(2 * x / (n * rho) * math.Log(math.Sqrt(x)/alpha))
}

func SampleRatio(units []int64, weights []int) float64 {
	if len(units) != len(weights) {
		return 0
	}
	var total float64
	var weight, groups int
	for i, w := range weights {
		if w <= 0 {
			if units[i] > 0 {
				return 0
			}
			continue
		}
		total += float64(units[i])
		weight += w
		groups++
	}
	if total == 0 || groups < 2 {
		return 1
	}
	var chi float64
	for i, w := range weights {
		if w <= 0 {
			continue
		}
		want := total * float64(w) / float64(weight)
		d := float64(units[i]) - want
		chi += d * d / want
	}
	return chiSquareTail(chi, groups-1)
}

func chiSquareTail(x float64, df int) float64 {
	if x <= 0 {
		return 1
	}
	h := x / 2
	var p, term float64
	i := 0.0
	if df%2 == 0 {
		term = math.Exp(-h)
	} else {
		p = math.Erfc(math.Sqrt(h))
		term = math.Exp(-h) * math.Sqrt(h) / math.Gamma(1.5)
		i = 0.5
	}
	for k := 0; k < df/2; k++ {
		p += term
		i++
		term *= h / i
	}
	return math.Min(1, p)
}
