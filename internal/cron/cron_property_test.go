package cron_test

import (
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"jijm/internal/cron"
)

type cronFieldSpec struct {
	name     string
	index    int
	min, max int
	names    []string
}

type expressionCase struct {
	expr string
	zone string
}

var monthFieldNames = []string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}
var weekdayFieldNames = []string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}

var cronFieldSpecs = []cronFieldSpec{
	{name: "minute", index: 0, min: 0, max: 59},
	{name: "hour", index: 1, min: 0, max: 23},
	{name: "day", index: 2, min: 1, max: 31},
	{name: "month", index: 3, min: 1, max: 12, names: monthFieldNames},
	{name: "weekday", index: 4, min: 0, max: 7, names: weekdayFieldNames},
}

var cronZones = []string{
	"UTC",
	"Asia/Shanghai",
	"America/New_York",
	"Europe/London",
	"Australia/Lord_Howe",
}

var parseSemanticAfters = []time.Time{
	time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	time.Date(2026, 2, 28, 23, 59, 30, 0, time.UTC),
	time.Date(2026, 7, 15, 12, 34, 56, 789, time.UTC),
}

var differentialExpressions = []string{
	"* * * * *",
	"*/15 * * * *",
	"30 2 * * *",
	"30 1 * * *",
	"45 1 * * *",
	"0 9 * * 1-5",
	"0 9 15 * 1",
	"5 0 1 * *",
	"0 12 * * 7",
	"0 12 * * SUN",
	"1-10/2 8-18 * * 1-5",
	"0,30 6,18 * * *",
	"0 9 */2 * *",
	"0 9 * * */2",
}

func onlyField(index int, field string) string {
	fields := [5]string{"*", "*", "*", "*", "*"}
	fields[index] = field
	return strings.Join(fields[:], " ")
}

func assertSameNext(t *testing.T, exprA, exprB, zone string, afters []time.Time) {
	t.Helper()
	cronA, err := cron.Parse(exprA, zone)
	if err != nil {
		t.Fatalf("Parse(%q, %q) = %v", exprA, zone, err)
	}
	cronB, err := cron.Parse(exprB, zone)
	if err != nil {
		t.Fatalf("Parse(%q, %q) = %v", exprB, zone, err)
	}
	for _, after := range afters {
		gotA, gotB := cronA.Next(after), cronB.Next(after)
		if !gotA.Equal(gotB) {
			t.Errorf("%q vs %q in %s after %s: %s != %s",
				exprA, exprB, zone, after.Format(time.RFC3339Nano),
				gotA.Format(time.RFC3339Nano), gotB.Format(time.RFC3339Nano))
		}
	}
}

func TestParsePropertyValid(t *testing.T) {
	t.Run("fixed", func(t *testing.T) {
		cases := []expressionCase{
			{expr: "* * * * *", zone: "UTC"},
			{expr: "  *\t*\t*   * *  ", zone: "UTC"},
			{expr: "0 0 1 JAN *", zone: "UTC"},
			{expr: "0 0 1 jan *", zone: "UTC"},
			{expr: "0 0 1 Jan *", zone: "UTC"},
			{expr: "0 0 1 DEC *", zone: "UTC"},
			{expr: "0 0 1 dec *", zone: "UTC"},
			{expr: "0 0 1 JAN-DEC *", zone: "UTC"},
			{expr: "0 0 1 jan-mar *", zone: "UTC"},
			{expr: "0 0 1 JAN,MAR,DEC *", zone: "UTC"},
			{expr: "0 0 1 Jan,Feb,Mar *", zone: "UTC"},
			{expr: "0 0 1 JAN-DEC/2 *", zone: "UTC"},
			{expr: "0 0 1 JAN-6 *", zone: "UTC"},
			{expr: "0 9 * * MON", zone: "UTC"},
			{expr: "0 9 * * mon", zone: "UTC"},
			{expr: "0 9 * * Mon", zone: "UTC"},
			{expr: "0 9 * * SUN", zone: "UTC"},
			{expr: "0 9 * * sun", zone: "UTC"},
			{expr: "0 9 * * SAT", zone: "UTC"},
			{expr: "0 9 * * MON-FRI", zone: "UTC"},
			{expr: "0 9 * * mon-fri", zone: "UTC"},
			{expr: "0 9 * * SUN-TUE", zone: "UTC"},
			{expr: "0 9 * * MON,WED,FRI", zone: "UTC"},
			{expr: "0 9 * * SUN-SAT/2", zone: "UTC"},
			{expr: "0 9 * * 0", zone: "UTC"},
			{expr: "0 9 * * 7", zone: "UTC"},
			{expr: "0 9 * * 0,7", zone: "UTC"},
			{expr: "0 9 * * 5-7", zone: "UTC"},
			{expr: "0 9 * * 0-7", zone: "UTC"},
			{expr: "0 9 * * 0-6", zone: "UTC"},
			{expr: "0 9 * * 7/1", zone: "UTC"},
			{expr: "0 9 * * SUN,7", zone: "UTC"},
			{expr: "0 9 * * 1-FRI", zone: "UTC"},
			{expr: "*/15 * * * *", zone: "UTC"},
			{expr: "1-10/2 * * * *", zone: "UTC"},
			{expr: "5/15 * * * *", zone: "UTC"},
			{expr: "0 0-23/6 * * *", zone: "UTC"},
			{expr: "0 0 1,15 * *", zone: "UTC"},
			{expr: "0 12 1-5,10-15 * 1-5", zone: "UTC"},
			{expr: "0,15,30,45 * * * *", zone: "UTC"},
			{expr: "*/60 * * * *", zone: "UTC"},
			{expr: "* */24 * * *", zone: "UTC"},
			{expr: "* * */31 * *", zone: "UTC"},
			{expr: "* * * */12 *", zone: "UTC"},
			{expr: "* * * * */8", zone: "UTC"},
			{expr: "59 23 31 12 7", zone: "UTC"},
		}
		for _, zone := range cronZones {
			cases = append(cases, expressionCase{expr: "* * * * *", zone: zone})
		}
		for _, tc := range cases {
			if _, err := cron.Parse(tc.expr, tc.zone); err != nil {
				t.Errorf("Parse(%q, %q) = %v", tc.expr, tc.zone, err)
			}
		}
	})

	t.Run("exhaustive_fields", func(t *testing.T) {
		for _, spec := range cronFieldSpecs {
			span := spec.max - spec.min + 1
			check := func(field string) {
				t.Helper()
				expr := onlyField(spec.index, field)
				if _, err := cron.Parse(expr, "UTC"); err != nil {
					t.Errorf("%s field %q rejected: %v", spec.name, field, err)
				}
			}
			for v := spec.min; v <= spec.max; v++ {
				check(strconv.Itoa(v))
			}
			for step := 1; step <= span; step++ {
				check("*/" + strconv.Itoa(step))
			}
			for lo := spec.min; lo <= spec.max; lo++ {
				for hi := lo; hi <= spec.max; hi++ {
					check(fmt.Sprintf("%d-%d", lo, hi))
					check(fmt.Sprintf("%d-%d/2", lo, hi))
					check(fmt.Sprintf("%d-%d/%d", lo, hi, span))
				}
			}
			for a := spec.min; a <= spec.max; a++ {
				for b := spec.min; b <= spec.max; b++ {
					check(fmt.Sprintf("%d,%d", a, b))
				}
			}
			if len(spec.names) > 0 {
				for i, name := range spec.names {
					for _, variant := range []string{strings.ToUpper(name), strings.ToLower(name), name[:1] + strings.ToLower(name[1:])} {
						check(variant)
						check(variant + "/2")
					}
					check(name + "," + strconv.Itoa(spec.min+i))
				}
				for i := 0; i < len(spec.names); i++ {
					for j := i; j < len(spec.names); j++ {
						check(spec.names[i] + "-" + spec.names[j])
						check(strings.ToLower(spec.names[i]) + "-" + strings.ToLower(spec.names[j]))
					}
				}
			}
		}
	})

	t.Run("generated_fields", func(t *testing.T) {
		r := rand.New(rand.NewSource(20260101))
		for i := 0; i < 500; i++ {
			var fields [5]string
			for _, spec := range cronFieldSpecs {
				fields[spec.index] = randomField(r, spec).text
			}
			expr := strings.Join(fields[:], " ")
			if _, err := cron.Parse(expr, "UTC"); err != nil {
				t.Fatalf("Parse(%q, %q) = %v", expr, "UTC", err)
			}
		}
	})

	t.Run("field_semantics", func(t *testing.T) {
		r := rand.New(rand.NewSource(20260202))
		for _, spec := range cronFieldSpecs {
			for i := 0; i < 40; i++ {
				gf := randomField(r, spec)
				assertSameNext(t,
					onlyField(spec.index, gf.text),
					onlyField(spec.index, canonicalField(gf.values)),
					"UTC", parseSemanticAfters)
			}
		}
		for i, name := range monthFieldNames {
			assertSameNext(t, onlyField(3, name), onlyField(3, strconv.Itoa(i+1)), "UTC", parseSemanticAfters)
			assertSameNext(t, onlyField(3, strings.ToLower(name)), onlyField(3, strconv.Itoa(i+1)), "UTC", parseSemanticAfters)
		}
		for i, name := range weekdayFieldNames {
			assertSameNext(t, onlyField(4, name), onlyField(4, strconv.Itoa(i)), "UTC", parseSemanticAfters)
			assertSameNext(t, onlyField(4, strings.ToLower(name)), onlyField(4, strconv.Itoa(i)), "UTC", parseSemanticAfters)
		}
		aliasPairs := [][2]string{
			{"0 9 * * MON", "0 9 * * 1"},
			{"0 9 * * sun", "0 9 * * 0"},
			{"0 9 * * 7", "0 9 * * SUN"},
			{"0 9 * * MON-FRI", "0 9 * * 1-5"},
			{"0 9 * * SUN-TUE", "0 9 * * 0-2"},
			{"0 0 1 JAN,MAR,DEC *", "0 0 1 1,3,12 *"},
			{"*/15 * * * *", "0,15,30,45 * * * *"},
			{"1-10/2 * * * *", "1,3,5,7,9 * * * *"},
			{"5/15 * * * *", "5,20,35,50 * * * *"},
			{"0 */6 * * *", "0 0,6,12,18 * * *"},
			{"0 0 */5 * *", "0 0 1,6,11,16,21,26,31 * *"},
			{"0 0 * * */2", "0 0 * * 0,2,4,6"},
			{"0 0 * JAN-DEC/2 *", "0 0 * 1,3,5,7,9,11 *"},
			{"0 9 * * SUN-SAT/2", "0 9 * * 0,2,4,6"},
		}
		for _, pair := range aliasPairs {
			assertSameNext(t, pair[0], pair[1], "UTC", parseSemanticAfters)
		}
	})
}

func TestParsePropertyInvalid(t *testing.T) {
	t.Run("fixed", func(t *testing.T) {
		cases := []expressionCase{
			{expr: "", zone: "UTC"},
			{expr: "   ", zone: "UTC"},
			{expr: "* * * *", zone: "UTC"},
			{expr: "* * * * * *", zone: "UTC"},
			{expr: "0 0 1 1 * 2026", zone: "UTC"},
			{expr: "60 * * * *", zone: "UTC"},
			{expr: "0,60 * * * *", zone: "UTC"},
			{expr: "1-60 * * * *", zone: "UTC"},
			{expr: "0-60 * * * *", zone: "UTC"},
			{expr: "* 24 * * *", zone: "UTC"},
			{expr: "* 0-24 * * *", zone: "UTC"},
			{expr: "* 25 * * *", zone: "UTC"},
			{expr: "* * 0 * *", zone: "UTC"},
			{expr: "* * 32 * *", zone: "UTC"},
			{expr: "* * 1-32 * *", zone: "UTC"},
			{expr: "* * 0-1 * *", zone: "UTC"},
			{expr: "* * 30-32 * *", zone: "UTC"},
			{expr: "* * * 0 *", zone: "UTC"},
			{expr: "* * * 13 *", zone: "UTC"},
			{expr: "* * * 1-13 *", zone: "UTC"},
			{expr: "* * * 0-12 *", zone: "UTC"},
			{expr: "* * * * 8", zone: "UTC"},
			{expr: "* * * * 0-8", zone: "UTC"},
			{expr: "* * * * 1,8", zone: "UTC"},
			{expr: "10-5 * * * *", zone: "UTC"},
			{expr: "23-0 * * * *", zone: "UTC"},
			{expr: "* * 31-1 * *", zone: "UTC"},
			{expr: "* * * DEC-JAN *", zone: "UTC"},
			{expr: "* * * * FRI-MON", zone: "UTC"},
			{expr: "* * * * 6-0", zone: "UTC"},
			{expr: "* * * * SAT-SUN", zone: "UTC"},
			{expr: "*/0 * * * *", zone: "UTC"},
			{expr: "1-10/0 * * * *", zone: "UTC"},
			{expr: "5/0 * * * *", zone: "UTC"},
			{expr: "*/-1 * * * *", zone: "UTC"},
			{expr: "*/x * * * *", zone: "UTC"},
			{expr: "1-10/abc * * * *", zone: "UTC"},
			{expr: "*/61 * * * *", zone: "UTC"},
			{expr: "1-10/61 * * * *", zone: "UTC"},
			{expr: "* */25 * * *", zone: "UTC"},
			{expr: "* * */32 * *", zone: "UTC"},
			{expr: "* * * */13 *", zone: "UTC"},
			{expr: "* * * * */9", zone: "UTC"},
			{expr: "0 0 1 JANUARY *", zone: "UTC"},
			{expr: "0 0 1 FOO *", zone: "UTC"},
			{expr: "0 0 1 JAN1 *", zone: "UTC"},
			{expr: "0 0 1 JAN-FOO *", zone: "UTC"},
			{expr: "0 0 1 FEB-JAN *", zone: "UTC"},
			{expr: "0 0 1 Sept *", zone: "UTC"},
			{expr: "* * * * MONDAY", zone: "UTC"},
			{expr: "* * * * FUNDAY", zone: "UTC"},
			{expr: "* * * * MO", zone: "UTC"},
			{expr: "* * * * WED-MON", zone: "UTC"},
			{expr: "* * * * MON-FUNDAY", zone: "UTC"},
			{expr: "* * * * 6-8/2", zone: "UTC"},
			{expr: "JAN * * * *", zone: "UTC"},
			{expr: "* MON * * *", zone: "UTC"},
			{expr: "* * JAN * *", zone: "UTC"},
			{expr: "* * * * JAN", zone: "UTC"},
			{expr: "1,,2 * * * *", zone: "UTC"},
			{expr: ",1 * * * *", zone: "UTC"},
			{expr: "1, * * * *", zone: "UTC"},
			{expr: "1- * * * *", zone: "UTC"},
			{expr: "-1 * * * *", zone: "UTC"},
			{expr: "1--2 * * * *", zone: "UTC"},
			{expr: "1-2-3 * * * *", zone: "UTC"},
			{expr: "*/ * * * *", zone: "UTC"},
			{expr: "*/2/3 * * * *", zone: "UTC"},
			{expr: "/2 * * * *", zone: "UTC"},
			{expr: "1/ * * * *", zone: "UTC"},
			{expr: "abc * * * *", zone: "UTC"},
			{expr: "* abc * * *", zone: "UTC"},
		}
		for _, tc := range cases {
			if _, err := cron.Parse(tc.expr, tc.zone); err == nil {
				t.Errorf("Parse(%q, %q) succeeded, want error", tc.expr, tc.zone)
			}
		}
	})

	t.Run("zones", func(t *testing.T) {
		for _, zone := range []string{"", "Local", "Mars/Olympus", "UTC+8", "Not/AZone"} {
			if _, err := cron.Parse("* * * * *", zone); err == nil {
				t.Errorf("Parse(%q, %q) succeeded, want error", "* * * * *", zone)
			}
		}
		if _, err := cron.Parse("0 9 * * MON", ""); err == nil {
			t.Errorf("Parse(%q, %q) succeeded, want error", "0 9 * * MON", "")
		}
	})

	t.Run("boundary_mutations", func(t *testing.T) {
		for _, spec := range cronFieldSpecs {
			span := spec.max - spec.min + 1
			badFields := []string{
				strconv.Itoa(spec.max + 1),
				strconv.Itoa(spec.min - 1),
				fmt.Sprintf("%d-%d", spec.min, spec.max+1),
				fmt.Sprintf("%d-%d", spec.min-1, spec.max),
				fmt.Sprintf("%d-%d", spec.max, spec.min),
				fmt.Sprintf("%d-%d/1", spec.max, spec.min),
				fmt.Sprintf("%d-%d/%d", spec.min, spec.max, span+1),
				"*/0",
				fmt.Sprintf("%d-%d/0", spec.min, spec.max),
				fmt.Sprintf("%d/0", spec.min),
				fmt.Sprintf("*/%d", span+1),
			}
			for _, field := range badFields {
				expr := onlyField(spec.index, field)
				if _, err := cron.Parse(expr, "UTC"); err == nil {
					t.Errorf("%s = %q accepted, want error (expr %q)", spec.name, field, expr)
				}
			}
		}
	})

	t.Run("mutated_generated_fields", func(t *testing.T) {
		r := rand.New(rand.NewSource(20260303))
		for i := 0; i < 400; i++ {
			var fields [5]string
			for _, spec := range cronFieldSpecs {
				fields[spec.index] = randomField(r, spec).text
			}
			spec := cronFieldSpecs[r.Intn(len(cronFieldSpecs))]
			span := spec.max - spec.min + 1
			switch r.Intn(4) {
			case 0:
				fields[spec.index] = strconv.Itoa(spec.max + 1)
			case 1:
				fields[spec.index] = strconv.Itoa(spec.min - 1)
			case 2:
				fields[spec.index] = fmt.Sprintf("%d-%d", spec.max, spec.min)
			default:
				fields[spec.index] = fmt.Sprintf("*/%d", span+1)
			}
			expr := strings.Join(fields[:], " ")
			if _, err := cron.Parse(expr, "UTC"); err == nil {
				t.Errorf("Parse(%q) succeeded after mutating %s field, want error", expr, spec.name)
			}
		}
	})
}

type generatedField struct {
	text   string
	values []int
}

func normalizedFieldValue(spec cronFieldSpec, v int) int {
	if spec.index == 4 && v == 7 {
		return 0
	}
	return v
}

func sortedFieldValues(spec cronFieldSpec, raw map[int]bool) []int {
	values := make([]int, 0, len(raw))
	seen := map[int]bool{}
	for v := range raw {
		n := normalizedFieldValue(spec, v)
		if !seen[n] {
			seen[n] = true
			values = append(values, n)
		}
	}
	sort.Ints(values)
	return values
}

func canonicalField(values []int) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = strconv.Itoa(v)
	}
	return strings.Join(parts, ",")
}

func renderFieldValue(r *rand.Rand, spec cronFieldSpec, v int) string {
	if len(spec.names) > 0 && v-spec.min >= 0 && v-spec.min < len(spec.names) && r.Intn(2) == 0 {
		name := spec.names[v-spec.min]
		switch r.Intn(3) {
		case 0:
			return strings.ToUpper(name)
		case 1:
			return strings.ToLower(name)
		default:
			return name[:1] + strings.ToLower(name[1:])
		}
	}
	return strconv.Itoa(v)
}

func randomFieldItem(r *rand.Rand, spec cronFieldSpec) (string, map[int]bool) {
	raw := map[int]bool{}
	span := spec.max - spec.min + 1
	switch r.Intn(4) {
	case 0:
		v := spec.min + r.Intn(span)
		raw[v] = true
		return renderFieldValue(r, spec, v), raw
	case 1:
		lo := spec.min + r.Intn(span)
		hi := lo + r.Intn(spec.max-lo+1)
		for v := lo; v <= hi; v++ {
			raw[v] = true
		}
		return renderFieldValue(r, spec, lo) + "-" + renderFieldValue(r, spec, hi), raw
	case 2:
		lo := spec.min + r.Intn(span)
		hi := lo + r.Intn(spec.max-lo+1)
		step := 1 + r.Intn(span)
		for v := lo; v <= hi; v += step {
			raw[v] = true
		}
		return fmt.Sprintf("%s-%s/%d", renderFieldValue(r, spec, lo), renderFieldValue(r, spec, hi), step), raw
	default:
		v := spec.min + r.Intn(span)
		step := 1 + r.Intn(span)
		for u := v; u <= spec.max; u += step {
			raw[u] = true
		}
		return fmt.Sprintf("%s/%d", renderFieldValue(r, spec, v), step), raw
	}
}

func randomField(r *rand.Rand, spec cronFieldSpec) generatedField {
	raw := map[int]bool{}
	var text string
	switch r.Intn(8) {
	case 0:
		text = "*"
		for v := spec.min; v <= spec.max; v++ {
			raw[v] = true
		}
	case 1:
		span := spec.max - spec.min + 1
		step := 1 + r.Intn(span)
		text = "*/" + strconv.Itoa(step)
		for v := spec.min; v <= spec.max; v += step {
			raw[v] = true
		}
	default:
		count := 1
		if r.Intn(2) == 0 {
			count = 1 + r.Intn(4)
		}
		parts := make([]string, 0, count)
		for i := 0; i < count; i++ {
			item, itemRaw := randomFieldItem(r, spec)
			parts = append(parts, item)
			for v := range itemRaw {
				raw[v] = true
			}
		}
		text = strings.Join(parts, ",")
	}
	return generatedField{text: text, values: sortedFieldValues(spec, raw)}
}

type clockShift struct {
	at     time.Time
	before int
	after  int
}

func (s clockShift) repeat() time.Duration {
	return time.Duration(s.before-s.after) * time.Second
}

func zoneOffset(loc *time.Location, t time.Time) int {
	_, offset := t.In(loc).Zone()
	return offset
}

func detectClockShifts(loc *time.Location, from, to time.Time) []clockShift {
	var shifts []clockShift
	prevOff := zoneOffset(loc, from)
	for t := from; t.Before(to); t = t.Add(time.Hour) {
		next := t.Add(time.Hour)
		nextOff := zoneOffset(loc, next)
		if nextOff != prevOff {
			for u := t.Add(time.Minute); !u.After(next); u = u.Add(time.Minute) {
				uOff := zoneOffset(loc, u)
				if uOff != prevOff {
					shifts = append(shifts, clockShift{at: u, before: prevOff, after: uOff})
					break
				}
			}
		}
		prevOff = nextOff
	}
	return shifts
}

func isRepeatedInstant(t time.Time, shifts []clockShift) bool {
	for _, s := range shifts {
		if s.after >= s.before {
			continue
		}
		if !t.Before(s.at) && t.Before(s.at.Add(s.repeat())) {
			return true
		}
	}
	return false
}

type oracleField struct {
	allowed [64]bool
	star    bool
}

type oracleExpr struct {
	minute, hour, day, month, weekday oracleField
}

func oracleNumber(text string, min int, names []string) (int, error) {
	for i, name := range names {
		if strings.EqualFold(text, name) {
			return i + min, nil
		}
	}
	v, err := strconv.Atoi(text)
	if err != nil {
		return 0, err
	}
	return v, nil
}

func parseOracleField(text string, min, max int, names []string) (oracleField, error) {
	var f oracleField
	span := max - min + 1
	for _, item := range strings.Split(text, ",") {
		base, stepText, stepped := strings.Cut(item, "/")
		step := 1
		if stepped {
			s, err := strconv.Atoi(stepText)
			if err != nil || s < 1 || s > span {
				return oracleField{}, fmt.Errorf("invalid step in %q", item)
			}
			step = s
		}
		low, high := min, max
		if base == "*" {
			f.star = true
		} else {
			start, end, ranged := strings.Cut(base, "-")
			lo, err := oracleNumber(start, min, names)
			if err != nil {
				return oracleField{}, err
			}
			low = lo
			high = lo
			if ranged {
				hi, err := oracleNumber(end, min, names)
				if err != nil {
					return oracleField{}, err
				}
				high = hi
			} else if stepped {
				high = max
			}
		}
		if low < min || high > max || high < low {
			return oracleField{}, fmt.Errorf("out of range in %q", item)
		}
		for n := low; n <= high; n += step {
			f.allowed[n] = true
		}
	}
	return f, nil
}

func parseOracle(expr string) (oracleExpr, error) {
	var out oracleExpr
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return out, fmt.Errorf("expected 5 fields in %q", expr)
	}
	specs := []struct {
		min, max int
		names    []string
	}{
		{0, 59, nil},
		{0, 23, nil},
		{1, 31, nil},
		{1, 12, monthFieldNames},
		{0, 7, weekdayFieldNames},
	}
	fields := []*oracleField{&out.minute, &out.hour, &out.day, &out.month, &out.weekday}
	for i, part := range parts {
		f, err := parseOracleField(part, specs[i].min, specs[i].max, specs[i].names)
		if err != nil {
			return oracleExpr{}, err
		}
		*fields[i] = f
	}
	if out.weekday.allowed[7] {
		out.weekday.allowed[0] = true
	}
	return out, nil
}

func (e oracleExpr) dayMatches(local time.Time) bool {
	dom := e.day.allowed[local.Day()]
	dow := e.weekday.allowed[int(local.Weekday())]
	if e.day.star || e.weekday.star {
		return dom && dow
	}
	return dom || dow
}

func oracleMatchesInstant(expr oracleExpr, loc *time.Location, shifts []clockShift, t time.Time) bool {
	local := t.In(loc)
	if local.Second() != 0 || local.Nanosecond() != 0 {
		return false
	}
	if !expr.month.allowed[int(local.Month())] {
		return false
	}
	if !expr.hour.allowed[local.Hour()] || !expr.minute.allowed[local.Minute()] {
		return false
	}
	if !expr.dayMatches(local) {
		return false
	}
	return !isRepeatedInstant(t, shifts)
}

func oracleNext(expr oracleExpr, loc *time.Location, shifts []clockShift, after time.Time, horizon time.Duration) (time.Time, bool) {
	start := after.Truncate(time.Minute).Add(time.Minute)
	end := after.Add(horizon)
	var seen [1440]bool
	seenDate := -1
	for t := start; !t.After(end); t = t.Add(time.Minute) {
		local := t.In(loc)
		if !expr.month.allowed[int(local.Month())] || !expr.hour.allowed[local.Hour()] || !expr.minute.allowed[local.Minute()] {
			continue
		}
		if !expr.dayMatches(local) {
			continue
		}
		localDate := local.Year()*10000 + int(local.Month())*100 + local.Day()
		if localDate != seenDate {
			seen = [1440]bool{}
			seenDate = localDate
		}
		index := local.Hour()*60 + local.Minute()
		if seen[index] || isRepeatedInstant(t, shifts) {
			continue
		}
		seen[index] = true
		return t, true
	}
	return time.Time{}, false
}

func randomAfterInstant(r *rand.Rand) time.Time {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t := base.Add(time.Duration(r.Intn(365*24*60)) * time.Minute)
	switch r.Intn(4) {
	case 0:
		return t
	case 1:
		return t.Add(time.Duration(r.Intn(60)) * time.Second)
	case 2:
		return t.Add(time.Duration(r.Intn(60))*time.Second + time.Duration(r.Intn(1_000_000_000)))
	default:
		return t.Add(time.Duration(r.Intn(1_000_000_000)))
	}
}

func buildDifferentialAfters(r *rand.Rand, shifts []clockShift, count int) []time.Time {
	var out []time.Time
	for _, s := range shifts {
		if s.at.Year() != 2026 {
			continue
		}
		if s.after < s.before {
			d := s.repeat()
			out = append(out,
				s.at.Add(-d-time.Minute),
				s.at.Add(-d),
				s.at.Add(-d/2),
				s.at.Add(-time.Second),
				s.at,
				s.at.Add(d/2),
				s.at.Add(d-time.Second),
				s.at.Add(d),
			)
		} else {
			out = append(out,
				s.at.Add(-2*time.Hour),
				s.at.Add(-time.Hour),
				s.at.Add(-time.Minute),
				s.at.Add(-time.Second),
				s.at.Add(time.Minute),
				s.at.Add(time.Hour),
				s.at.Add(2*time.Hour),
			)
		}
	}
	for len(out) < count {
		out = append(out, randomAfterInstant(r))
	}
	if len(out) > count {
		out = out[:count]
	}
	return out
}

func loadCorpusZones(t *testing.T) ([]*time.Location, [][]clockShift) {
	t.Helper()
	locations := make([]*time.Location, len(cronZones))
	shifts := make([][]clockShift, len(cronZones))
	for i, zone := range cronZones {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatalf("LoadLocation(%q) = %v", zone, err)
		}
		locations[i] = loc
		shifts[i] = detectClockShifts(loc,
			time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC),
			time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC))
	}
	return locations, shifts
}

func corpusZoneIndex(zone string) int {
	for i, z := range cronZones {
		if z == zone {
			return i
		}
	}
	return -1
}

func checkNextAgainstOracle(t *testing.T, expr, zone string, oe oracleExpr, c cron.Cron, loc *time.Location, shifts []clockShift, after time.Time, horizon time.Duration) {
	t.Helper()
	got := c.Next(after)
	want, found := oracleNext(oe, loc, shifts, after, horizon)
	if found {
		if !got.Equal(want) {
			t.Errorf("expr=%q zone=%s after=%s got=%s want=%s",
				expr, zone, after.Format(time.RFC3339Nano), got.Format(time.RFC3339Nano), want.Format(time.RFC3339Nano))
		}
		if !got.After(after) {
			t.Errorf("expr=%q zone=%s after=%s got=%s is not strictly after",
				expr, zone, after.Format(time.RFC3339Nano), got.Format(time.RFC3339Nano))
		}
		if !oracleMatchesInstant(oe, loc, shifts, got) {
			t.Errorf("expr=%q zone=%s after=%s got=%s does not locally match the expression",
				expr, zone, after.Format(time.RFC3339Nano), got.Format(time.RFC3339Nano))
		}
		return
	}
	if !got.IsZero() && !got.After(after.Add(horizon)) {
		t.Errorf("expr=%q zone=%s after=%s got=%s without oracle match inside horizon",
			expr, zone, after.Format(time.RFC3339Nano), got.Format(time.RFC3339Nano))
	}
}

func TestNextDifferentialOracle(t *testing.T) {
	const horizon = 35 * 24 * time.Hour
	locations, shifts := loadCorpusZones(t)
	oracleExprs := make([]oracleExpr, len(differentialExpressions))
	for i, expr := range differentialExpressions {
		oe, err := parseOracle(expr)
		if err != nil {
			t.Fatalf("oracle parse %q = %v", expr, err)
		}
		oracleExprs[i] = oe
	}
	r := rand.New(rand.NewSource(20260101))
	for ei, expr := range differentialExpressions {
		oe := oracleExprs[ei]
		for zi, zone := range cronZones {
			c, err := cron.Parse(expr, zone)
			if err != nil {
				t.Fatalf("Parse(%q, %q) = %v", expr, zone, err)
			}
			loc := locations[zi]
			zoneShifts := shifts[zi]
			afters := buildDifferentialAfters(r, zoneShifts, 25)
			t.Run(fmt.Sprintf("expr%02d_%s", ei, zone), func(t *testing.T) {
				for _, after := range afters {
					checkNextAgainstOracle(t, expr, zone, oe, c, loc, zoneShifts, after, horizon)
				}
			})
		}
	}

	t.Run("calendar_edges", func(t *testing.T) {
		edges := []struct {
			expr  string
			zone  string
			after string
		}{
			{"5 0 1 2 *", "UTC", "2026-01-31T23:59:59Z"},
			{"5 0 1 2 *", "America/New_York", "2026-02-01T04:45:00Z"},
			{"5 0 1 2 *", "UTC", "2026-02-01T00:05:00Z"},
			{"5 0 31 * *", "UTC", "2026-01-31T00:00:00Z"},
			{"5 0 31 * *", "UTC", "2026-01-31T00:05:00Z"},
			{"5 0 31 * *", "UTC", "2026-02-01T00:00:00Z"},
			{"0 9 29 2 *", "UTC", "2026-02-28T00:00:00Z"},
			{"0 9 29 2 *", "Europe/London", "2026-12-31T00:00:00Z"},
			{"0 1 8 3 *", "America/New_York", "2026-03-08T05:30:00Z"},
			{"0 1 8 3 *", "America/New_York", "2026-03-08T06:00:00Z"},
			{"0 2 * * *", "America/New_York", "2026-03-08T06:00:00Z"},
			{"30 2 * * *", "Australia/Lord_Howe", "2026-10-03T15:00:00Z"},
			{"0 9 15 * 1", "UTC", "2026-06-07T10:00:00Z"},
			{"0 9 15 * 1", "UTC", "2026-06-15T09:00:00Z"},
		}
		for i, edge := range edges {
			after, err := time.Parse(time.RFC3339Nano, edge.after)
			if err != nil {
				t.Fatalf("edge %d after %q = %v", i, edge.after, err)
			}
			oe, err := parseOracle(edge.expr)
			if err != nil {
				t.Fatalf("edge %d oracle parse %q = %v", i, edge.expr, err)
			}
			c, err := cron.Parse(edge.expr, edge.zone)
			if err != nil {
				t.Fatalf("edge %d Parse(%q, %q) = %v", i, edge.expr, edge.zone, err)
			}
			zi := corpusZoneIndex(edge.zone)
			if zi < 0 {
				t.Fatalf("edge %d unknown zone %q", i, edge.zone)
			}
			t.Run(fmt.Sprintf("edge%02d", i), func(t *testing.T) {
				checkNextAgainstOracle(t, edge.expr, edge.zone, oe, c, locations[zi], shifts[zi], after, horizon)
			})
		}
	})
}

func TestNextLaws(t *testing.T) {
	t.Run("wildcard_utc_next_whole_minute", func(t *testing.T) {
		c, err := cron.Parse("* * * * *", "UTC")
		if err != nil {
			t.Fatal(err)
		}
		samples := []string{
			"2026-01-01T00:00:00Z",
			"2026-01-01T00:00:00.000000001Z",
			"2026-01-01T00:00:59.999999999Z",
			"2026-06-15T12:34:00Z",
			"2026-06-15T12:34:30Z",
			"2026-12-31T23:59:00Z",
			"2026-12-31T23:59:59.999Z",
		}
		for _, sample := range samples {
			after, err := time.Parse(time.RFC3339Nano, sample)
			if err != nil {
				t.Fatal(err)
			}
			want := after.Truncate(time.Minute).Add(time.Minute)
			got := c.Next(after)
			if !got.Equal(want) {
				t.Errorf("after %s: Next = %s, want %s",
					after.Format(time.RFC3339Nano), got.Format(time.RFC3339Nano), want.Format(time.RFC3339Nano))
			}
		}
	})

	t.Run("strictly_after_whole_minute_and_repeatable", func(t *testing.T) {
		samples := []string{
			"2026-01-01T00:00:00Z",
			"2026-03-08T06:59:30Z",
			"2026-03-08T07:00:00Z",
			"2026-10-25T00:30:15.5Z",
			"2026-11-01T05:30:00Z",
			"2026-11-01T06:30:00Z",
			"2026-12-31T23:59:59.999Z",
		}
		afters := make([]time.Time, len(samples))
		for i, sample := range samples {
			after, err := time.Parse(time.RFC3339Nano, sample)
			if err != nil {
				t.Fatal(err)
			}
			afters[i] = after
		}
		for _, expr := range differentialExpressions {
			for _, zone := range cronZones {
				c, err := cron.Parse(expr, zone)
				if err != nil {
					t.Fatal(err)
				}
				for _, after := range afters {
					got := c.Next(after)
					if got.IsZero() {
						t.Errorf("expr=%q zone=%s after=%s returned zero", expr, zone, after.Format(time.RFC3339Nano))
						continue
					}
					if !got.After(after) {
						t.Errorf("expr=%q zone=%s after=%s got=%s is not strictly after",
							expr, zone, after.Format(time.RFC3339Nano), got.Format(time.RFC3339Nano))
					}
					if got.Second() != 0 || got.Nanosecond() != 0 {
						t.Errorf("expr=%q zone=%s after=%s got=%s is not a whole minute",
							expr, zone, after.Format(time.RFC3339Nano), got.Format(time.RFC3339Nano))
					}
					again := c.Next(got.Add(-time.Nanosecond))
					if !again.Equal(got) {
						t.Errorf("expr=%q zone=%s after=%s got=%s, repeat from %s = %s",
							expr, zone, after.Format(time.RFC3339Nano), got.Format(time.RFC3339Nano),
							got.Add(-time.Nanosecond).Format(time.RFC3339Nano), again.Format(time.RFC3339Nano))
					}
				}
			}
		}
	})
}
