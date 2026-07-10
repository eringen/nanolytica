package sqlitedb

import (
	"database/sql/driver"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"modernc.org/sqlite"
)

func number(v driver.Value) float64 {
	switch n := v.(type) {
	case int64:
		return float64(n)
	case float64:
		return n
	case string:
		x, _ := strconv.ParseFloat(n, 64)
		return x
	}
	return 0
}
func text(v driver.Value) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
func location(v driver.Value) *time.Location {
	loc, err := time.LoadLocation(text(v))
	if err != nil {
		return time.UTC
	}
	return loc
}
func instant(v driver.Value) time.Time { return time.UnixMilli(int64(number(v))).UTC() }

// Calendar functions use Go's IANA timezone data, including historical DST.
func init() {
	functions := map[string]struct {
		n int32
		f func([]driver.Value) driver.Value
	}{
		"toDate": {2, func(a []driver.Value) driver.Value { return instant(a[0]).In(location(a[1])).Format("2006-01-02") }},
		"toHour": {2, func(a []driver.Value) driver.Value { return int64(instant(a[0]).In(location(a[1])).Hour()) }},
		"formatDateTime": {3, func(a []driver.Value) driver.Value {
			format := strings.NewReplacer("%Y", "2006", "%m", "01", "%d", "02", "%H", "15", "%M", "04", "%S", "05", "%z", "-0700").Replace(text(a[1]))
			return instant(a[0]).In(location(a[2])).Format(format)
		}},
		"toUnixTimestamp": {1, func(a []driver.Value) driver.Value { return instant(a[0]).Unix() }},
		"addSeconds":      {2, func(a []driver.Value) driver.Value { return int64(number(a[0])) + int64(number(a[1]))*1000 }},
		"toInt64":         {1, func(a []driver.Value) driver.Value { return int64(number(a[0])) }},
		"toString":        {1, func(a []driver.Value) driver.Value { return text(a[0]) }},
		"intDiv": {2, func(a []driver.Value) driver.Value {
			if number(a[1]) == 0 {
				return nil
			}
			return int64(number(a[0])) / int64(number(a[1]))
		}},
		"position": {2, func(a []driver.Value) driver.Value { return int64(strings.Index(text(a[0]), text(a[1])) + 1) }},
		"startsWith": {2, func(a []driver.Value) driver.Value {
			if strings.HasPrefix(text(a[0]), text(a[1])) {
				return int64(1)
			}
			return int64(0)
		}},
		"endsWith": {2, func(a []driver.Value) driver.Value {
			if strings.HasSuffix(text(a[0]), text(a[1])) {
				return int64(1)
			}
			return int64(0)
		}},
		"match": {2, func(a []driver.Value) driver.Value {
			ok, _ := regexp.MatchString(text(a[1]), text(a[0]))
			if ok {
				return int64(1)
			}
			return int64(0)
		}},
		"cohort_start": {3, func(a []driver.Value) driver.Value {
			t := instant(a[0]).In(location(a[1]))
			y, m, d := t.Date()
			day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
			if text(a[2]) == "month" {
				day = time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
			} else {
				day = day.AddDate(0, 0, -(int(t.Weekday())+6)%7)
			}
			return day.UnixMilli()
		}},
		"dateDiff": {3, func(a []driver.Value) driver.Value {
			x, y := instant(a[1]), instant(a[2])
			switch text(a[0]) {
			case "month":
				return int64((y.Year()-x.Year())*12 + int(y.Month()-x.Month()))
			case "week":
				return int64(y.Sub(x).Hours() / 168)
			case "day":
				return int64(y.Sub(x).Hours() / 24)
			default:
				return int64(y.Sub(x).Seconds())
			}
		}},
	}
	for name, f := range functions {
		sqlite.MustRegisterDeterministicScalarFunction(name, f.n, func(_ *sqlite.FunctionContext, values []driver.Value) (driver.Value, error) { return f.f(values), nil })
	}
	sqlite.MustRegisterFunction("percentile75", &sqlite.FunctionImpl{NArgs: 1, MakeAggregate: func(sqlite.FunctionContext) (sqlite.AggregateFunction, error) { return &percentile{}, nil }})
	for _, name := range []string{"first_by", "last_by"} {
		sqlite.MustRegisterFunction(name, &sqlite.FunctionImpl{NArgs: 2, MakeAggregate: func(sqlite.FunctionContext) (sqlite.AggregateFunction, error) {
			return &orderedValue{last: name == "last_by"}, nil
		}})
	}
}

type percentile struct{ values []float64 }

func (p *percentile) Step(_ *sqlite.FunctionContext, a []driver.Value) error {
	if a[0] != nil {
		p.values = append(p.values, number(a[0]))
	}
	return nil
}
func (p *percentile) WindowInverse(*sqlite.FunctionContext, []driver.Value) error {
	return fmt.Errorf("percentile75 cannot be used as a moving window")
}
func (p *percentile) WindowValue(*sqlite.FunctionContext) (driver.Value, error) {
	if len(p.values) == 0 {
		return nil, nil
	}
	sort.Float64s(p.values)
	return p.values[int(math.Ceil(float64(len(p.values))*.75))-1], nil
}
func (p *percentile) Final(*sqlite.FunctionContext) { p.values = nil }

type orderedValue struct {
	value         driver.Value
	at            float64
	present, last bool
}

func (v *orderedValue) Step(_ *sqlite.FunctionContext, a []driver.Value) error {
	at := number(a[1])
	if !v.present || (v.last && at > v.at) || (!v.last && at < v.at) {
		v.present = true
		v.at = at
		if s, ok := a[0].(string); ok {
			v.value = strings.Clone(s)
		} else {
			v.value = a[0]
		}
	}
	return nil
}
func (v *orderedValue) WindowInverse(*sqlite.FunctionContext, []driver.Value) error {
	return fmt.Errorf("ordered aggregate cannot be used as a moving window")
}
func (v *orderedValue) WindowValue(*sqlite.FunctionContext) (driver.Value, error) {
	return v.value, nil
}
func (v *orderedValue) Final(*sqlite.FunctionContext) { v.value = nil }
