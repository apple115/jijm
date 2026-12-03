package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type field struct {
	values uint64
	star   bool
}

func (f field) has(n int) bool { return f.values&(uint64(1)<<n) != 0 }

type Cron struct {
	minute, hour, day, month, weekday field
	zone                              *time.Location
}

func Parse(expression, zone string) (Cron, error) {
	var c Cron
	if zone == "" || zone == "Local" {
		return c, fmt.Errorf("请选择明确的时区")
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return c, fmt.Errorf("无效时区 %q", zone)
	}
	parts := strings.Fields(expression)
	if len(parts) != 5 {
		return c, fmt.Errorf("cron 表达式需要 5 段")
	}
	c.zone = location
	fields := []*field{&c.minute, &c.hour, &c.day, &c.month, &c.weekday}
	minimum := []int{0, 0, 1, 1, 0}
	maximum := []int{59, 23, 31, 12, 7}
	for i, f := range fields {
		var names []string
		switch i {
		case 3:
			names = strings.Fields("JAN FEB MAR APR MAY JUN JUL AUG SEP OCT NOV DEC")
		case 4:
			names = strings.Fields("SUN MON TUE WED THU FRI SAT")
		}
		if *f, err = parseField(parts[i], minimum[i], maximum[i], names); err != nil {
			return Cron{}, fmt.Errorf("cron 第 %d 段 %q 无效", i+1, parts[i])
		}
	}
	if c.weekday.has(7) {
		c.weekday.values |= 1
	}
	return c, nil
}

func parseField(value string, min, max int, names []string) (field, error) {
	var out field
	invalid := fmt.Errorf("invalid cron field")
	number := func(s string) (int, error) {
		for i, name := range names {
			if strings.EqualFold(s, name) {
				return i + min, nil
			}
		}
		return strconv.Atoi(s)
	}
	for _, item := range strings.Split(value, ",") {
		base, stepText, stepped := strings.Cut(item, "/")
		step := 1
		if stepped {
			var err error
			step, err = strconv.Atoi(stepText)
			if err != nil || step < 1 || step > max-min+1 {
				return field{}, invalid
			}
		}
		low, high := min, max
		if base == "*" {
			out.star = true
		} else {
			start, end, ranged := strings.Cut(base, "-")
			var err error
			low, err = number(start)
			if err != nil {
				return field{}, invalid
			}
			switch {
			case ranged:
				high, err = number(end)
				if err != nil {
					return field{}, invalid
				}
			case !stepped:
				high = low
			}
		}
		if low < min || high > max || high < low {
			return field{}, invalid
		}
		for n := low; n <= high; n += step {
			out.values |= uint64(1) << n
		}
	}
	return out, nil
}

// Next returns the next matching local minute, or zero if there is none.
// Iterating by civil day handles sparse schedules without scanning years of
// minutes. Iterating real minutes within that day handles DST transitions.
func (c Cron) Next(after time.Time) time.Time {
	if c.zone == nil {
		return time.Time{}
	}
	y, m, d := after.In(c.zone).Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	limit := day.AddDate(8, 0, 1)
	for ; day.Before(limit); day = day.AddDate(0, 0, 1) {
		if !c.month.has(int(day.Month())) || !c.matchesDay(day) {
			continue
		}
		start := day.Add(-24 * time.Hour)
		end := day.Add(48 * time.Hour)
		seen := [24 * 60]bool{}
		for candidate := start; candidate.Before(end); candidate = candidate.Add(time.Minute) {
			local := candidate.In(c.zone)
			year, month, date := local.Date()
			if year != day.Year() || month != day.Month() || date != day.Day() {
				continue
			}
			hour, minute := local.Hour(), local.Minute()
			index := hour*60 + minute
			if seen[index] || !c.hour.has(hour) || !c.minute.has(minute) {
				continue
			}
			seen[index] = true
			if candidate.After(after) {
				return candidate
			}
		}
	}
	return time.Time{}
}

func (c Cron) matchesDay(day time.Time) bool {
	monthDay := c.day.has(day.Day())
	weekDay := c.weekday.has(int(day.Weekday()))
	if c.day.star || c.weekday.star {
		return monthDay && weekDay
	}
	return monthDay || weekDay
}
