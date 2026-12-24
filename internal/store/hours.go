package store

import "time"

// Hours limits internet access to part of the week. No days means no limit.
type Hours struct {
	Days     uint8  // bit 0 is Monday
	From, To uint16 // minutes after midnight; From after To runs overnight
}

// Closed reports whether t falls outside the hours. A stretch that runs
// overnight belongs to the day it starts on. Equal times mean the whole day.
func (h Hours) Closed(t time.Time) bool {
	if h.Days == 0 {
		return false
	}
	day := (int(t.Weekday()) + 6) % 7
	on := func(d int) bool { return h.Days&(1<<((d+7)%7)) != 0 }
	m, from, to := t.Hour()*60+t.Minute(), int(h.From), int(h.To)
	switch {
	case from == to:
		return !on(day)
	case from < to:
		return !on(day) || m < from || m >= to
	}
	return !(on(day) && m >= from || on(day-1) && m < to)
}

// HasDay reports whether day, counted from Monday as 0, is one of the days.
func (h Hours) HasDay(day int) bool { return h.Days&(1<<day) != 0 }
