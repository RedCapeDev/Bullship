package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"time"
)

const (
	MaxExperimentEvents   = 1000
	maxExperimentUnit     = 128
	maxExperimentValue    = 1e12
	maxExperimentPending  = 100_000
	experimentEventWindow = time.Hour
	ExposureMetric        = -1
)

var maxExperimentUnits int64 = 2_000_000

var batchID = regexp.MustCompile(`^[0-9a-f]{32}$`)

type ExposureEvent struct {
	Experiment string `json:"experiment"`
	Unit       string `json:"unit"`
	Variant    int    `json:"variant"`
	At         int64  `json:"at"`
}

type ValueEvent struct {
	Experiment string  `json:"experiment"`
	Metric     string  `json:"metric"`
	Unit       string  `json:"unit"`
	Value      float64 `json:"value"`
	At         int64   `json:"at"`
}

type ExperimentBatch struct {
	ID        string          `json:"id"`
	Exposures []ExposureEvent `json:"exposures"`
	Values    []ValueEvent    `json:"values"`
}

type ExperimentTotal struct {
	Metric    int
	Variant   int
	Units     int64
	Converted int64
	Sum       float64
	SumSq     float64
}

func (b ExperimentBatch) validate() error {
	if !batchID.MatchString(b.ID) {
		return fmt.Errorf("%w: a batch needs an id of 32 hex characters", ErrInvalid)
	}
	if len(b.Exposures)+len(b.Values) > MaxExperimentEvents {
		return fmt.Errorf("%w: more than %d events", ErrInvalid, MaxExperimentEvents)
	}
	valid := func(experiment, unit string, at int64) bool {
		return ValidKey(experiment) && unit != "" && len(unit) <= maxExperimentUnit && at > 0
	}
	for _, e := range b.Exposures {
		if !valid(e.Experiment, e.Unit, e.At) || e.Variant < 0 || e.Variant >= maxExperimentVariants {
			return fmt.Errorf("%w: an exposure needs an experiment, a unit of 1 to %d bytes, a variant and a time", ErrInvalid, maxExperimentUnit)
		}
	}
	for _, v := range b.Values {
		if !valid(v.Experiment, v.Unit, v.At) || !ValidKey(v.Metric) || math.IsNaN(v.Value) || math.Abs(v.Value) > maxExperimentValue {
			return fmt.Errorf("%w: a value needs an experiment, a metric, a unit of 1 to %d bytes, a time and a number up to %g", ErrInvalid, maxExperimentUnit, maxExperimentValue)
		}
	}
	return nil
}

func (e *Experiment) unitID(unit string) int64 {
	mac := hmac.New(sha256.New, e.salt)
	mac.Write([]byte(unit))
	return int64(binary.BigEndian.Uint64(mac.Sum(nil)))
}

type totalKey struct {
	experiment      int64
	metric, variant int
}

type ingest struct {
	ctx      context.Context
	tx       *sql.Tx
	now      int64
	totals   map[totalKey]*ExperimentTotal
	mismatch map[int64]int64
	room     map[int64]int64
	pending  int64
	stmts    map[string]*sql.Stmt
}

func (s *Store) IngestExperimentEvents(ctx context.Context, env string, projects []string, b ExperimentBatch) error {
	if err := b.validate(); err != nil {
		return err
	}
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		now := s.crNow().UnixMilli()
		result, err := tx.ExecContext(ctx, `INSERT INTO experiment_batches(id,at) VALUES(?,?) ON CONFLICT DO NOTHING`, env+":"+b.ID, now)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return err
		}
		in := &ingest{ctx: ctx, tx: tx, now: now, totals: map[totalKey]*ExperimentTotal{}, mismatch: map[int64]int64{}, room: map[int64]int64{}, pending: -1, stmts: map[string]*sql.Stmt{}}
		find := func(key string) *Experiment {
			e, ok := s.experiments[key]
			if !ok || e.State != ExperimentRunning || e.Env != env {
				return nil
			}
			if len(projects) > 0 && !slices.Contains(projects, "*") && !slices.Contains(projects, s.defs[e.Flag].Project) {
				return nil
			}
			return e
		}
		for _, x := range b.Exposures {
			if e := find(x.Experiment); e != nil {
				if err := in.expose(e, x); err != nil {
					return err
				}
			}
		}
		for _, v := range b.Values {
			e := find(v.Experiment)
			if e == nil {
				continue
			}
			metric := slices.IndexFunc(e.Metrics, func(m ExperimentMetric) bool { return m.Key == v.Metric })
			if metric < 0 {
				continue
			}
			if err := in.value(e, metric, e.unitID(v.Unit), v.Value, in.clamp(v.At)); err != nil {
				return err
			}
		}
		return in.finish()
	})
}

func (in *ingest) stmt(query string) (*sql.Stmt, error) {
	if st, ok := in.stmts[query]; ok {
		return st, nil
	}
	st, err := in.tx.PrepareContext(in.ctx, query)
	if err == nil {
		in.stmts[query] = st
	}
	return st, err
}

func (in *ingest) exec(query string, args ...any) (sql.Result, error) {
	st, err := in.stmt(query)
	if err != nil {
		return nil, err
	}
	return st.ExecContext(in.ctx, args...)
}

func (in *ingest) scan(query string, dest []any, args ...any) error {
	st, err := in.stmt(query)
	if err != nil {
		return err
	}
	return st.QueryRowContext(in.ctx, args...).Scan(dest...)
}

func (in *ingest) clamp(at int64) int64 {
	return min(max(at, in.now-experimentEventWindow.Milliseconds()), in.now)
}

func (in *ingest) total(e *Experiment, metric, variant int) *ExperimentTotal {
	key := totalKey{e.id, metric, variant}
	t := in.totals[key]
	if t == nil {
		t = &ExperimentTotal{}
		in.totals[key] = t
	}
	return t
}

func (in *ingest) expose(e *Experiment, x ExposureEvent) error {
	variant, ok := e.variantFor(x.Unit)
	if !ok || variant != x.Variant {
		in.mismatch[e.id]++
		return nil
	}
	unit, at := e.unitID(x.Unit), in.clamp(x.At)
	result, err := in.exec(`UPDATE experiment_units SET exposed_at=min(exposed_at,?) WHERE experiment=? AND unit=?`, at, e.id, unit)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n > 0 {
		return err
	}
	room, known := in.room[e.id]
	if !known {
		if err := in.scan(`SELECT ? - coalesce(sum(units),0) FROM experiment_totals WHERE experiment=? AND metric=?`,
			[]any{&room}, maxExperimentUnits, e.id, ExposureMetric); err != nil {
			return err
		}
	}
	in.room[e.id] = room
	if room <= 0 {
		return nil
	}
	in.room[e.id]--
	if _, err := in.exec(`INSERT INTO experiment_units(experiment,unit,variant,exposed_at) VALUES(?,?,?,?)`, e.id, unit, variant, at); err != nil {
		return err
	}
	in.total(e, ExposureMetric, variant).Units++
	return in.claimPending(e, unit)
}

type pendingValue struct {
	metric int
	value  float64
	at     int64
}

func (in *ingest) claimPending(e *Experiment, unit int64) error {
	if err := in.countPending(); err != nil || in.pending == 0 {
		return err
	}
	st, err := in.stmt(`SELECT metric,value,at FROM experiment_pending WHERE experiment=? AND unit=? ORDER BY id`)
	if err != nil {
		return err
	}
	rows, err := st.QueryContext(in.ctx, e.id, unit)
	if err != nil {
		return err
	}
	defer rows.Close()
	var waiting []pendingValue
	for rows.Next() {
		var p pendingValue
		if err := rows.Scan(&p.metric, &p.value, &p.at); err != nil {
			return err
		}
		waiting = append(waiting, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil || len(waiting) == 0 {
		return err
	}
	if _, err := in.exec(`DELETE FROM experiment_pending WHERE experiment=? AND unit=?`, e.id, unit); err != nil {
		return err
	}
	for _, p := range waiting {
		if err := in.value(e, p.metric, unit, p.value, p.at); err != nil {
			return err
		}
	}
	return nil
}

func (in *ingest) value(e *Experiment, metric int, unit int64, value float64, at int64) error {
	var variant int
	var exposed int64
	err := in.scan(`SELECT variant,exposed_at FROM experiment_units WHERE experiment=? AND unit=?`, []any{&variant, &exposed}, e.id, unit)
	if errors.Is(err, sql.ErrNoRows) {
		return in.wait(e, metric, unit, value, at)
	}
	if err != nil || at < exposed {
		return err
	}
	var before float64
	err = in.scan(`SELECT sum FROM experiment_values WHERE experiment=? AND metric=? AND unit=?`, []any{&before}, e.id, metric, unit)
	first := errors.Is(err, sql.ErrNoRows)
	if err != nil && !first {
		return err
	}
	after := before + value
	if e.Metrics[metric].Kind == MetricConversion {
		if !first {
			return nil
		}
		after = 1
	}
	if _, err := in.exec(`INSERT INTO experiment_values(experiment,metric,unit,n,sum) VALUES(?,?,?,1,?)
		ON CONFLICT(experiment,metric,unit) DO UPDATE SET n=n+1, sum=excluded.sum`, e.id, metric, unit, after); err != nil {
		return err
	}
	t := in.total(e, metric, variant)
	if first {
		t.Converted++
	}
	t.Sum += after - before
	t.SumSq += after*after - before*before
	return nil
}

func (in *ingest) countPending() error {
	if in.pending >= 0 {
		return nil
	}
	return in.scan(`SELECT coalesce(max(id)-min(id)+1,0) FROM experiment_pending`, []any{&in.pending})
}

func (in *ingest) wait(e *Experiment, metric int, unit int64, value float64, at int64) error {
	if err := in.countPending(); err != nil {
		return err
	}
	if in.pending >= maxExperimentPending {
		return nil
	}
	in.pending++
	_, err := in.exec(`INSERT INTO experiment_pending(experiment,metric,unit,value,at,received_at) VALUES(?,?,?,?,?,?)`,
		e.id, metric, unit, value, at, in.now)
	return err
}

func (in *ingest) finish() error {
	for key, t := range in.totals {
		if _, err := in.exec(`INSERT INTO experiment_totals(experiment,metric,variant,units,converted,sum,sum_sq) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(experiment,metric,variant) DO UPDATE SET units=units+excluded.units, converted=converted+excluded.converted,
				sum=sum+excluded.sum, sum_sq=sum_sq+excluded.sum_sq`,
			key.experiment, key.metric, key.variant, t.Units, t.Converted, t.Sum, t.SumSq); err != nil {
			return err
		}
	}
	for id, n := range in.mismatch {
		if _, err := in.exec(`UPDATE experiments SET mismatched=mismatched+? WHERE id=?`, n, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ExperimentTotals(ctx context.Context, key string) (totals []ExperimentTotal, mismatched int64, err error) {
	s.mu.RLock()
	e, ok := s.experiments[key]
	s.mu.RUnlock()
	if !ok {
		return nil, 0, fmt.Errorf("%w: experiment %s", ErrNotFound, key)
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT mismatched FROM experiments WHERE id=?`, e.id).Scan(&mismatched); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: experiment %s", ErrNotFound, key)
			}
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT metric,variant,units,converted,sum,sum_sq FROM experiment_totals WHERE experiment=?`, e.id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t ExperimentTotal
			if err := rows.Scan(&t.Metric, &t.Variant, &t.Units, &t.Converted, &t.Sum, &t.SumSq); err != nil {
				return err
			}
			totals = append(totals, t)
		}
		return rows.Err()
	})
	return totals, mismatched, err
}
