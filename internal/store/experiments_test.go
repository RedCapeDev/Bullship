package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/eval"
	"github.com/bullship-industries/bullship/internal/database"
)

func abState(percent float64) State {
	return State{Enabled: true, Default: json.RawMessage(`"off"`), Rules: []eval.Rule{{
		Rollout:  &eval.Rollout{Percent: percent},
		Variants: []eval.Variant{{Value: json.RawMessage(`"a"`), Weight: 500}, {Value: json.RawMessage(`"b"`), Weight: 500}},
	}}}
}

func experimentStore(t *testing.T) (*Store, string) {
	t.Helper()
	st, path := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "ab"}))
	mustNil(t, st.PutState(bg, "production", "ab", abState(50)))
	_, err := st.PutExperiment(bg, Experiment{Key: "exp", Env: "production", Flag: "ab", Metrics: []ExperimentMetric{
		{Key: "buy", Kind: MetricConversion, Primary: true}, {Key: "spend", Kind: MetricValue}}}, "default", "")
	mustNil(t, err)
	_, err = st.StartExperiment(bg, "exp", "default")
	mustNil(t, err)
	return st, path
}

func batchOf(n int) ExperimentBatch { return ExperimentBatch{ID: fmt.Sprintf("%032x", n)} }

func exposure(st *Store, unit string, at time.Time) ExposureEvent {
	v, _ := st.experiments["exp"].variantFor(unit)
	return ExposureEvent{Experiment: "exp", Unit: unit, Variant: v, At: at.UnixMilli()}
}

func valueEvent(metric, unit string, value float64, at time.Time) ValueEvent {
	return ValueEvent{Experiment: "exp", Metric: metric, Unit: unit, Value: value, At: at.UnixMilli()}
}

func totalsOf(t *testing.T, st *Store) (map[[2]int]ExperimentTotal, int64) {
	t.Helper()
	list, mismatched, err := st.ExperimentTotals(bg, "exp")
	mustNil(t, err)
	out := map[[2]int]ExperimentTotal{}
	for _, total := range list {
		out[[2]int{total.Metric, total.Variant}] = total
	}
	return out, mismatched
}

func sumTotals(totals map[[2]int]ExperimentTotal, metric int) (out ExperimentTotal) {
	for key, total := range totals {
		if key[0] == metric {
			out.Units += total.Units
			out.Converted += total.Converted
			out.Sum += total.Sum
			out.SumSq += total.SumSq
		}
	}
	return out
}

func rowCount(t *testing.T, st *Store, table string) (n int) {
	t.Helper()
	mustNil(t, st.db.QueryRow(`SELECT count(*) FROM `+table).Scan(&n))
	return n
}

func TestExperimentCountsEachUnitOnce(t *testing.T) {
	st, _ := experimentStore(t)
	now := time.Now()
	b := batchOf(1)
	b.Exposures = []ExposureEvent{exposure(st, "u1", now), exposure(st, "u1", now.Add(-time.Minute)), exposure(st, "u2", now)}
	b.Values = []ValueEvent{valueEvent("buy", "u1", 7, now), valueEvent("buy", "u1", 7, now), valueEvent("spend", "u1", 3, now), valueEvent("spend", "u1", 4, now),
		valueEvent("spend", "u2", 9, now.Add(-30*time.Minute)), valueEvent("nothing", "u1", 1, now)}
	mustNil(t, st.IngestExperimentEvents(bg, "production", nil, b))
	mustNil(t, st.IngestExperimentEvents(bg, "production", nil, b))
	b.ID = batchOf(2).ID
	b.Values = nil
	mustNil(t, st.IngestExperimentEvents(bg, "production", nil, b))
	totals, mismatched := totalsOf(t, st)
	if got := sumTotals(totals, ExposureMetric); got.Units != 2 || mismatched != 0 {
		t.Fatalf("exposures %+v, mismatched %d", got, mismatched)
	}
	if got := sumTotals(totals, 0); got.Converted != 1 || got.Sum != 1 || got.SumSq != 1 {
		t.Fatalf("conversion %+v", got)
	}
	if got := sumTotals(totals, 1); got.Converted != 1 || got.Sum != 7 || got.SumSq != 49 {
		t.Fatalf("value %+v", got)
	}
}

func TestExperimentKeepsValuesThatArriveFirst(t *testing.T) {
	st, _ := experimentStore(t)
	now := time.Now()
	b := batchOf(1)
	b.Values = []ValueEvent{valueEvent("buy", "u1", 1, now), valueEvent("spend", "u1", 5, now.Add(-time.Minute))}
	mustNil(t, st.IngestExperimentEvents(bg, "production", nil, b))
	if n := rowCount(t, st, "experiment_pending"); n != 2 {
		t.Fatalf("pending = %d", n)
	}
	b = batchOf(2)
	b.Exposures = []ExposureEvent{exposure(st, "u1", now.Add(-time.Second))}
	mustNil(t, st.IngestExperimentEvents(bg, "production", nil, b))
	totals, _ := totalsOf(t, st)
	if sumTotals(totals, 0).Converted != 1 || sumTotals(totals, 1).Converted != 0 {
		t.Fatalf("totals %+v", totals)
	}
	if n := rowCount(t, st, "experiment_pending"); n != 0 {
		t.Fatalf("pending after the exposure = %d", n)
	}
}

func TestExperimentIgnoresWhatItCannotTrust(t *testing.T) {
	st, _ := experimentStore(t)
	now := time.Now()
	wrong := exposure(st, "u1", now)
	wrong.Variant = 1 - wrong.Variant
	unknown := exposure(st, "u1", now)
	unknown.Experiment = "other"
	b := batchOf(1)
	b.Exposures = []ExposureEvent{wrong, unknown}
	mustNil(t, st.IngestExperimentEvents(bg, "production", nil, b))
	b = batchOf(2)
	b.Exposures = []ExposureEvent{exposure(st, "u2", now)}
	mustNil(t, st.IngestExperimentEvents(bg, "production", []string{"elsewhere"}, b))
	b.ID = batchOf(3).ID
	mustNil(t, st.IngestExperimentEvents(bg, "development", nil, b))
	totals, mismatched := totalsOf(t, st)
	if len(totals) != 0 || mismatched != 1 {
		t.Fatalf("totals %+v, mismatched %d", totals, mismatched)
	}
	valid := exposure(st, "u1", now)
	for name, change := range map[string]func(*ExperimentBatch){
		"batch id":   func(b *ExperimentBatch) { b.ID = "x" },
		"empty unit": func(b *ExperimentBatch) { b.Exposures[0].Unit = "" },
		"long unit":  func(b *ExperimentBatch) { b.Exposures[0].Unit = fmt.Sprintf("%0129d", 1) },
		"no time":    func(b *ExperimentBatch) { b.Exposures[0].At = 0 },
		"variant":    func(b *ExperimentBatch) { b.Exposures[0].Variant = -1 },
		"huge value": func(b *ExperimentBatch) { b.Values = []ValueEvent{valueEvent("buy", "u", 1e13, now)} },
		"nan":        func(b *ExperimentBatch) { b.Values = []ValueEvent{valueEvent("buy", "u", math.NaN(), now)} },
		"too many":   func(b *ExperimentBatch) { b.Values = make([]ValueEvent, MaxExperimentEvents) },
	} {
		b := batchOf(9)
		b.Exposures = []ExposureEvent{valid}
		change(&b)
		if err := st.IngestExperimentEvents(bg, "production", nil, b); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExperimentUnitLimit(t *testing.T) {
	old := maxExperimentUnits
	maxExperimentUnits = 3
	t.Cleanup(func() { maxExperimentUnits = old })
	st, _ := experimentStore(t)
	for i := range 3 {
		b := batchOf(i)
		for u := range 2 {
			b.Exposures = append(b.Exposures, exposure(st, fmt.Sprintf("u%d-%d", i, u), time.Now()))
		}
		mustNil(t, st.IngestExperimentEvents(bg, "production", nil, b))
	}
	totals, _ := totalsOf(t, st)
	if got := sumTotals(totals, ExposureMetric).Units; got != 3 || rowCount(t, st, "experiment_units") != 3 {
		t.Fatalf("units = %d", got)
	}
}

func TestExperimentTotalsMatchRowsUnderLoad(t *testing.T) {
	st, _ := experimentStore(t)
	now := time.Now()
	var wg sync.WaitGroup
	for w := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(w)))
			for i := range 10 {
				b := batchOf(w*100 + i)
				for range 60 {
					unit := fmt.Sprint("u", r.Intn(150))
					b.Exposures = append(b.Exposures, exposure(st, unit, now.Add(-time.Minute)))
					b.Values = append(b.Values, valueEvent("spend", fmt.Sprint("u", r.Intn(200)), float64(r.Intn(20)-5), now), valueEvent("buy", unit, 1, now))
				}
				if err := st.IngestExperimentEvents(bg, "production", nil, b); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	totals, _ := totalsOf(t, st)
	rows, err := st.db.Query(`SELECT v.metric,u.variant,count(*),sum(v.sum),sum(v.sum*v.sum) FROM experiment_values v
		JOIN experiment_units u ON u.experiment=v.experiment AND u.unit=v.unit GROUP BY 1,2`)
	mustNil(t, err)
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var metric, variant int
		var want ExperimentTotal
		mustNil(t, rows.Scan(&metric, &variant, &want.Converted, &want.Sum, &want.SumSq))
		got := totals[[2]int{metric, variant}]
		if got.Converted != want.Converted || got.Sum != want.Sum || got.SumSq != want.SumSq {
			t.Errorf("metric %d variant %d: totals %+v, rows %+v", metric, variant, got, want)
		}
		seen++
	}
	mustNil(t, rows.Err())
	if seen != 4 {
		t.Fatalf("%d groups", seen)
	}
}

func TestExperimentLocksItsRules(t *testing.T) {
	st, _ := experimentStore(t)
	bypass := context.Background()
	refuse := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v, want a conflict", name, err)
		}
	}
	set := func(change func(*State)) error {
		s := abState(50)
		change(&s)
		return st.PutState(bypass, "production", "ab", s)
	}
	refuse("lower rollout", set(func(s *State) { s.Rules[0].Rollout.Percent = 40 }))
	refuse("weights", set(func(s *State) { s.Rules[0].Variants[0].Weight, s.Rules[0].Variants[1].Weight = 600, 400 }))
	refuse("sticky", set(func(s *State) { s.Rules[0].Rollout.Stickiness = "account" }))
	refuse("rule above", set(func(s *State) { s.Rules = append([]eval.Rule{{Value: json.RawMessage(`"a"`)}}, s.Rules...) }))
	refuse("no rules", set(func(s *State) { s.Rules = nil }))
	refuse("clear", st.ClearState(bg, "production", "ab"))
	refuse("delete flag", st.DeleteFlag(bg, "ab"))
	mustNil(t, st.PutProject(bg, Project{Key: "p2", Name: "P2"}))
	refuse("move flag", st.PutFlag(bg, FlagDef{Key: "ab", Project: "p2"}))
	refuse("delete environment", st.DeleteEnv(bg, "production"))
	refuse("delete experiment", st.DeleteExperiment(bg, "exp", "default"))
	mustNil(t, set(func(s *State) { s.Enabled = false }))
	mustNil(t, set(func(s *State) { s.Default = json.RawMessage(`"z"`) }))
	mustNil(t, set(func(s *State) { s.Rules[0].Rollout.Percent = 80 }))
	mustNil(t, set(func(s *State) { s.Rules[0].Rollout = nil }))
	if f, _ := st.Get("production", "ab"); f.Experiment == nil || f.Experiment.Key != "exp" {
		t.Fatalf("the flag does not name its experiment: %+v", f.Experiment)
	}
	_, err := st.StopExperiment(bg, "exp", "default")
	mustNil(t, err)
	if f, _ := st.Get("production", "ab"); f.Experiment != nil {
		t.Fatal("a stopped experiment is still served")
	}
	mustNil(t, set(func(s *State) { s.Rules = nil }))
	mustNil(t, st.DeleteFlag(bg, "ab"))
	if len(st.Experiments()) != 0 || rowCount(t, st, "experiments") != 0 {
		t.Fatal("the experiment outlived its flag")
	}
}

func TestExperimentLocksItsSegments(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "ab"}))
	conditions := func(v string) []eval.Condition { return []eval.Condition{{Attr: "plan", Op: "eq", Value: v}} }
	mustNil(t, st.PutSegment(bg, SegmentDef{Key: "beta", Name: "Beta", Conditions: conditions("a")}))
	s := abState(50)
	s.Rules[0].Segments = []string{"beta"}
	mustNil(t, st.PutState(bg, "production", "ab", s))
	_, err := st.PutExperiment(bg, Experiment{Key: "exp", Env: "production", Flag: "ab", Metrics: []ExperimentMetric{{Key: "buy", Kind: MetricConversion}}}, "default", "")
	mustNil(t, err)
	_, err = st.StartExperiment(bg, "exp", "default")
	mustNil(t, err)
	if err := st.PutSegment(bg, SegmentDef{Key: "beta", Name: "Beta", Conditions: conditions("b")}); !errors.Is(err, ErrConflict) {
		t.Fatalf("segment edit: %v", err)
	}
	mustNil(t, st.PutSegment(bg, SegmentDef{Key: "beta", Name: "Renamed", Conditions: conditions("a")}))
}

func TestExperimentSurvivesReopen(t *testing.T) {
	st, path := experimentStore(t)
	b := batchOf(1)
	b.Exposures = []ExposureEvent{exposure(st, "u1", time.Now())}
	mustNil(t, st.IngestExperimentEvents(bg, "production", nil, b))
	before, _ := st.Experiment("exp")
	mustNil(t, st.db.Close())
	db, err := database.Open(path)
	mustNil(t, err)
	t.Cleanup(func() { db.Close() })
	again, err := New(db)
	mustNil(t, err)
	after, _ := again.Experiment("exp")
	if string(before.salt) != string(after.salt) || len(after.salt) != 32 || after.State != ExperimentRunning || !after.StartedAt.Equal(*before.StartedAt) {
		t.Fatalf("before %+v\nafter %+v", before, after)
	}
	b.ID = batchOf(2).ID
	mustNil(t, again.IngestExperimentEvents(bg, "production", nil, b))
	totals, _ := totalsOf(t, again)
	if got := sumTotals(totals, ExposureMetric).Units; got != 1 {
		t.Fatalf("units = %d", got)
	}
	if f, _ := again.Get("production", "ab"); f.Experiment == nil {
		t.Fatal("the flag lost its experiment")
	}
}

func TestExperimentPurge(t *testing.T) {
	st, _ := experimentStore(t)
	now := time.Now()
	st.crNow = func() time.Time { return now }
	b := batchOf(1)
	b.Exposures = []ExposureEvent{exposure(st, "u1", now)}
	b.Values = []ValueEvent{valueEvent("buy", "u1", 1, now), valueEvent("buy", "nobody", 1, now)}
	mustNil(t, st.IngestExperimentEvents(bg, "production", nil, b))
	_, err := st.StopExperiment(bg, "exp", "default")
	mustNil(t, err)
	mustNil(t, st.PurgeExperiments(bg))
	if rowCount(t, st, "experiment_units") != 1 || rowCount(t, st, "experiment_pending") != 1 || rowCount(t, st, "experiment_batches") != 1 {
		t.Fatal("fresh rows were deleted")
	}
	now = now.Add(2 * time.Hour)
	mustNil(t, st.PurgeExperiments(bg))
	if rowCount(t, st, "experiment_units") != 1 || rowCount(t, st, "experiment_pending") != 0 || rowCount(t, st, "experiment_batches") != 0 {
		t.Fatal("wrong rows after two hours")
	}
	now = now.Add(91 * 24 * time.Hour)
	mustNil(t, st.PurgeExperiments(bg))
	if rowCount(t, st, "experiment_units") != 0 || rowCount(t, st, "experiment_values") != 0 || rowCount(t, st, "experiment_purges") != 0 {
		t.Fatal("unit rows are still there after the retention")
	}
	totals, _ := totalsOf(t, st)
	if sumTotals(totals, 0).Converted != 1 {
		t.Fatalf("the result was lost: %+v", totals)
	}
	mustNil(t, st.DeleteExperiment(bg, "exp", "default"))
	if rowCount(t, st, "experiment_totals") != 0 {
		t.Fatal("totals outlived the experiment")
	}
}

func TestExperimentStartChecks(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "ab"}))
	try := func(name string, s State, control int) {
		t.Helper()
		mustNil(t, st.PutState(bg, "production", "ab", s))
		_, exists := st.Experiment("exp")
		project := ""
		if exists {
			project = "default"
		}
		_, err := st.PutExperiment(bg, Experiment{Key: "exp", Env: "production", Flag: "ab", Control: control, Metrics: []ExperimentMetric{{Key: "buy", Kind: MetricConversion}}}, "default", project)
		mustNil(t, err)
		if _, err := st.StartExperiment(bg, "exp", "default"); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
	disabled := abState(50)
	disabled.Enabled = false
	try("disabled", disabled, 0)
	single := abState(50)
	single.Rules[0].Variants[0].Weight, single.Rules[0].Variants[1].Weight = 1000, 0
	try("one served variant", single, 0)
	try("missing control", abState(50), 2)
	plain := abState(50)
	plain.Rules[0].Variants, plain.Rules[0].Value = nil, json.RawMessage(`"a"`)
	try("no variants", plain, 0)
	plain.Rules = nil
	try("no rule", plain, 0)
	for name, metrics := range map[string][]ExperimentMetric{
		"none":        nil,
		"kind":        {{Key: "a", Kind: "x"}},
		"repeat":      {{Key: "a", Kind: MetricValue, Primary: true}, {Key: "a", Kind: MetricValue}},
		"no primary":  {{Key: "a", Kind: MetricValue}, {Key: "b", Kind: MetricValue}},
		"two primary": {{Key: "a", Kind: MetricValue, Primary: true}, {Key: "b", Kind: MetricValue, Primary: true}},
	} {
		if _, err := st.PutExperiment(bg, Experiment{Key: "x", Env: "production", Flag: "ab", Metrics: metrics}, "default", ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
