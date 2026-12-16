// Package parser parses short Russian quick-add phrases used by the Telegram bot,
// e.g. "завтра 10:00 врач", "через 2 часа выключить духовку", "20.12 весь день отпуск".
package parser

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var ErrEmpty = errors.New("не указан текст")

type Result struct {
	Title    string
	At       *time.Time // UTC; nil when no date/time expression was found
	EndAt    *time.Time // UTC; optional event end (exclusive for all-day ranges)
	DateOnly bool       // only a date was given (no time of day)
	AllDay   bool       // explicit "весь день" marker
	Repeat   string     // "", daily, weekly, monthly, yearly
}

type repeatPrefix struct {
	phrase string
	repeat string
}

var repeatPrefixes = []repeatPrefix{
	{"каждый день ", "daily"},
	{"ежедневно ", "daily"},
	{"каждую неделю ", "weekly"},
	{"еженедельно ", "weekly"},
	{"каждый месяц ", "monthly"},
	{"ежемесячно ", "monthly"},
	{"каждый год ", "yearly"},
	{"ежегодно ", "yearly"},
}

var (
	reRelative     = regexp.MustCompile(`(?i)^через\s+(\d+)\s*(минут[ауы]?|минуты|мин|час(?:а|ов)?|ч|день|дня|дней|недел[юи]|недели|недель|месяц(?:а|ев)?)(?:[\s,]+|$)`)
	reDayWord      = regexp.MustCompile(`(?i)^(сегодня|завтра|послезавтра)(?:[\s,]+|$)`)
	reDateDot      = regexp.MustCompile(`^(\d{1,2})\.(\d{1,2})(?:\.(\d{4}))?(?:[\s,]+|$)`)
	reDateISO      = regexp.MustCompile(`^(\d{4})-(\d{1,2})-(\d{1,2})(?:[\s,]+|$)`)
	reWeekday      = regexp.MustCompile(`(?i)^(?:в\s+|во\s+)?(понедельник|вторник|среду|четверг|пятницу|субботу|воскресенье|пн|вт|ср|чт|пт|сб|вс)(?:[\s,]+|$)`)
	reAllDay       = regexp.MustCompile(`(?i)^весь\s+день(?:[\s,]+|$)`)
	reTime         = regexp.MustCompile(`^(?:в\s+|к\s+)?(\d{1,2}):(\d{2})(?:[\s,]+|$)`)
	reTrailingTime = regexp.MustCompile(`^(.*\S)\s+(?:в\s+|к\s+)?(\d{1,2}):(\d{2})\s*$`)

	reAllDayRange = regexp.MustCompile(`(?i)^(?:с\s+)?(\d{1,2})\.(\d{1,2})(?:\.(\d{4}))?\s*(?:[-–—]|по)\s*(\d{1,2})\.(\d{1,2})(?:\.(\d{4}))?(?:[\s,]+|$)`)
	reTimeRange1  = regexp.MustCompile(`(?i)^с\s+(\d{1,2}):(\d{2})\s+до\s+(\d{1,2}):(\d{2})(?:[\s,]+|$)`)
	reTimeRange2  = regexp.MustCompile(`^(?:в\s+|к\s+)?(\d{1,2}):(\d{2})\s*[-–—]\s*(\d{1,2}):(\d{2})(?:[\s,]+|$)`)
	reTimeRange3  = regexp.MustCompile(`(?i)^(?:в\s+|к\s+)?(\d{1,2}):(\d{2})\s+до\s+(\d{1,2}):(\d{2})(?:[\s,]+|$)`)
	reDuration    = regexp.MustCompile(`(?i)^на\s+(\d+)\s*(минут[ауы]?|минуты|мин|час(?:а|ов)?|ч|день|дня|дней)(?:[\s,]+|$)`)
)

// parseDurationPrefix parses "на 1 час ...", "на 30 минут ...", "на 2 дня ...".
func parseDurationPrefix(s string) (minutes int, days int, rest string, ok bool, err error) {
	sm := reDuration.FindStringSubmatch(s)
	if sm == nil {
		return 0, 0, s, false, nil
	}
	n, _ := strconv.Atoi(sm[1])
	if n <= 0 {
		return 0, 0, "", false, fmt.Errorf("длительность должна быть больше нуля")
	}
	unit := strings.ToLower(sm[2])
	switch {
	case strings.HasPrefix(unit, "мин"):
		minutes = n
	case strings.HasPrefix(unit, "ч"):
		minutes = n * 60
	case unit == "день" || unit == "дня" || unit == "дней":
		days = n
	default:
		return 0, 0, "", false, fmt.Errorf("не понял длительность: %s", sm[2])
	}
	return minutes, days, s[len(sm[0]):], true, nil
}

// parseTimeRange parses "с 10:00 до 11:30", "10:00-11:30", "10:00 до 11:30".
func parseTimeRange(s string) (sh, smin, eh, emin int, rest string, ok bool, err error) {
	var m []string
	for _, re := range []*regexp.Regexp{reTimeRange1, reTimeRange2, reTimeRange3} {
		if m = re.FindStringSubmatch(s); m != nil {
			break
		}
	}
	if m == nil {
		return 0, 0, 0, 0, s, false, nil
	}
	sh, _ = strconv.Atoi(m[1])
	smin, _ = strconv.Atoi(m[2])
	eh, _ = strconv.Atoi(m[3])
	emin, _ = strconv.Atoi(m[4])
	if sh > 23 || smin > 59 || eh > 23 || emin > 59 {
		return 0, 0, 0, 0, "", false, fmt.Errorf("некорректное время: %s–%s", m[1]+":"+m[2], m[3]+":"+m[4])
	}
	if eh*60+emin <= sh*60+smin {
		return 0, 0, 0, 0, "", false, fmt.Errorf("время окончания должно быть позже начала")
	}
	return sh, smin, eh, emin, s[len(m[0]):], true, nil
}

// parseAllDayRange parses "20.12–25.12 отпуск" / "с 20.12 по 25.12 отпуск".
// The end date is inclusive for the user; EndAt is stored exclusive (next day midnight).
func parseAllDayRange(s string, today time.Time, loc *time.Location) (start, endExclusive time.Time, rest string, ok bool, err error) {
	sm := reAllDayRange.FindStringSubmatch(s)
	if sm == nil {
		return time.Time{}, time.Time{}, s, false, nil
	}
	sd, _ := strconv.Atoi(sm[1])
	smo, _ := strconv.Atoi(sm[2])
	ed, _ := strconv.Atoi(sm[4])
	emo, _ := strconv.Atoi(sm[5])
	sy := today.Year()
	sYearSpecified := sm[3] != ""
	if sYearSpecified {
		sy, _ = strconv.Atoi(sm[3])
	}
	sdDate, valid := validDate(sy, smo, sd, loc)
	if !valid {
		return time.Time{}, time.Time{}, "", false, fmt.Errorf("некорректная дата: %02d.%02d", sd, smo)
	}
	if !sYearSpecified && sdDate.Before(today) {
		nd, ny, ok := nextValidDate(sy, smo, sd, loc)
		if !ok {
			return time.Time{}, time.Time{}, "", false, fmt.Errorf("некорректная дата: %02d.%02d", sd, smo)
		}
		sdDate, sy = nd, ny
	}
	ey := sy
	eYearSpecified := sm[6] != ""
	if eYearSpecified {
		ey, _ = strconv.Atoi(sm[6])
	}
	edDate, valid := validDate(ey, emo, ed, loc)
	if !valid {
		return time.Time{}, time.Time{}, "", false, fmt.Errorf("некорректная дата: %02d.%02d", ed, emo)
	}
	if !eYearSpecified && edDate.Before(sdDate) {
		if !sYearSpecified && emo == smo {
			return time.Time{}, time.Time{}, "", false, fmt.Errorf("дата окончания раньше даты начала: %02d.%02d", ed, emo)
		}
		nd, ny, ok := nextValidDate(ey, emo, ed, loc)
		if !ok {
			return time.Time{}, time.Time{}, "", false, fmt.Errorf("некорректная дата: %02d.%02d", ed, emo)
		}
		edDate, ey = nd, ny
	}
	if edDate.Before(sdDate) {
		return time.Time{}, time.Time{}, "", false, fmt.Errorf("дата окончания раньше даты начала: %02d.%02d", ed, emo)
	}
	start = sdDate.UTC()
	endExclusive = edDate.AddDate(0, 0, 1).UTC()
	return start, endExclusive, s[len(sm[0]):], true, nil
}

func cleanTitle(s string) (string, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, "-—–:, ")
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ErrEmpty
	}
	return s, nil
}

func parseClock(s string) (h, m int, rest string, ok bool, err error) {
	sm := reTime.FindStringSubmatch(s)
	if sm == nil {
		return 0, 0, s, false, nil
	}
	h, _ = strconv.Atoi(sm[1])
	m, _ = strconv.Atoi(sm[2])
	if h > 23 || m > 59 {
		return 0, 0, "", false, fmt.Errorf("некорректное время: %s", sm[1]+":"+sm[2])
	}
	return h, m, s[len(sm[0]):], true, nil
}

func localDate(t time.Time, loc *time.Location) time.Time {
	lt := t.In(loc)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
}

func atLocal(date time.Time, h, m int, loc *time.Location) time.Time {
	return time.Date(date.Year(), date.Month(), date.Day(), h, m, 0, 0, loc).UTC()
}

func validDate(y, mo, d int, loc *time.Location) (time.Time, bool) {
	if mo < 1 || mo > 12 || d < 1 || d > 31 {
		return time.Time{}, false
	}
	t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, loc)
	if t.Day() != d || int(t.Month()) != mo || t.Year() != y {
		return time.Time{}, false
	}
	return t, true
}

func nextValidDate(y, mo, d int, loc *time.Location) (time.Time, int, bool) {
	for i := 1; i <= 8; i++ {
		if t, ok := validDate(y+i, mo, d, loc); ok {
			return t, y + i, true
		}
	}
	return time.Time{}, 0, false
}

func addMonthsClamp(t time.Time, months int, loc *time.Location) time.Time {
	lt := t.In(loc)
	total := lt.Year()*12 + int(lt.Month()) - 1 + months
	ny := total / 12
	nm := total%12 + 1
	last := time.Date(ny, time.Month(nm)+1, 0, 0, 0, 0, 0, loc).Day()
	d := lt.Day()
	if d > last {
		d = last
	}
	return time.Date(ny, time.Month(nm), d, lt.Hour(), lt.Minute(), lt.Second(), 0, loc).UTC()
}

func addDurationFrom(start time.Time, minutes, days int, loc *time.Location) time.Time {
	t := start
	if days > 0 {
		t = t.In(loc).AddDate(0, 0, days).UTC()
	}
	if minutes > 0 {
		t = t.Add(time.Duration(minutes) * time.Minute)
	}
	return t
}

// applyTimedDuration consumes an optional "на 1 час"/"на 30 минут" prefix and
// sets EndAt relative to the timed start.
func applyTimedDuration(res *Result, rest string, start time.Time, loc *time.Location) (string, error) {
	minutes, days, rest2, ok, err := parseDurationPrefix(rest)
	if err != nil {
		return "", err
	}
	if !ok {
		return rest, nil
	}
	end := addDurationFrom(start, minutes, days, loc)
	if !end.After(start) {
		return "", fmt.Errorf("длительность должна быть больше нуля")
	}
	res.EndAt = &end
	return rest2, nil
}

// applyAllDayDuration consumes an optional "на 2 дня" prefix for an all-day start.
func applyAllDayDuration(res *Result, rest string, start time.Time, loc *time.Location) (string, error) {
	minutes, days, rest2, ok, err := parseDurationPrefix(rest)
	if err != nil {
		return "", err
	}
	if !ok {
		return rest, nil
	}
	if minutes > 0 {
		return "", fmt.Errorf("для длительности в часах укажите время начала")
	}
	end := addDurationFrom(start, 0, days, loc)
	if !end.After(start) {
		return "", fmt.Errorf("длительность должна быть больше нуля")
	}
	res.EndAt = &end
	return rest2, nil
}

// Parse extracts a title and an optional time expression from input.
func Parse(input string, now time.Time, loc *time.Location) (Result, error) {
	if loc == nil {
		loc = time.UTC
	}
	now = now.Truncate(time.Second)
	nowLocal := now.In(loc)
	today := localDate(nowLocal, loc)

	s := strings.TrimSpace(input)
	if s == "" {
		return Result{}, ErrEmpty
	}

	var res Result
	lower := strings.ToLower(s)
	for _, p := range repeatPrefixes {
		bare := strings.TrimSpace(p.phrase)
		if lower == bare {
			res.Repeat = p.repeat
			s = ""
			break
		}
		if strings.HasPrefix(lower, p.phrase) {
			res.Repeat = p.repeat
			s = strings.TrimSpace(s[len(p.phrase):])
			break
		}
	}
	if s == "" {
		return Result{}, ErrEmpty
	}

	// All-day ranges: "с 20.12 по 25.12 отпуск" / "20.12–25.12 отпуск".
	if start, end, rest, ok, err := parseAllDayRange(s, today, loc); err != nil {
		return Result{}, err
	} else if ok {
		title, err := cleanTitle(rest)
		if err != nil {
			return Result{}, err
		}
		res.Title = title
		res.At = &start
		res.EndAt = &end
		res.DateOnly = true
		res.AllDay = true
		return res, nil
	}

	// Relative expressions: "через 2 часа ...".
	if sm := reRelative.FindStringSubmatch(s); sm != nil {
		n, _ := strconv.Atoi(sm[1])
		unit := strings.ToLower(sm[2])
		var at time.Time
		switch {
		case strings.HasPrefix(unit, "мин"):
			at = now.Add(time.Duration(n) * time.Minute)
		case strings.HasPrefix(unit, "ч"):
			at = now.Add(time.Duration(n) * time.Hour)
		case unit == "день" || unit == "дня" || unit == "дней":
			at = nowLocal.AddDate(0, 0, n).UTC()
		case strings.HasPrefix(unit, "недел"):
			at = nowLocal.AddDate(0, 0, 7*n).UTC()
		case strings.HasPrefix(unit, "месяц"):
			at = addMonthsClamp(nowLocal, n, loc)
		default:
			return Result{}, fmt.Errorf("не понял срок: %s", sm[2])
		}
		res.At = &at
		rest, err := applyTimedDuration(&res, s[len(sm[0]):], at, loc)
		if err != nil {
			return Result{}, err
		}
		title, err := cleanTitle(rest)
		if err != nil {
			return Result{}, err
		}
		res.Title = title
		return res, nil
	}

	// Day words: сегодня / завтра / послезавтра.
	if sm := reDayWord.FindStringSubmatch(s); sm != nil {
		word := strings.ToLower(sm[1])
		offset := 0
		switch word {
		case "завтра":
			offset = 1
		case "послезавтра":
			offset = 2
		}
		baseDate := time.Date(today.Year(), today.Month(), today.Day()+offset, 0, 0, 0, 0, loc)
		rest := s[len(sm[0]):]
		if all := reAllDay.FindString(rest); all != "" {
			res.AllDay = true
			rest = rest[len(all):]
		}
		if !res.AllDay {
			if sh, smin, eh, emin, after, ok, err := parseTimeRange(rest); err != nil {
				return Result{}, err
			} else if ok {
				at := atLocal(baseDate, sh, smin, loc)
				end := atLocal(baseDate, eh, emin, loc)
				if !end.After(at) {
					return Result{}, fmt.Errorf("время окончания должно быть позже начала")
				}
				if !at.After(now) && word == "сегодня" {
					return Result{}, fmt.Errorf("время уже прошло: %s", sm[1]+" "+fmt.Sprintf("%02d:%02d", sh, smin))
				}
				rest = after
				res.At = &at
				res.EndAt = &end
				res.DateOnly = false
			} else {
				h, m, afterTime, hasTime, err := parseClock(rest)
				if err != nil {
					return Result{}, err
				}
				if hasTime {
					at := atLocal(baseDate, h, m, loc)
					if !at.After(now) && word == "сегодня" {
						return Result{}, fmt.Errorf("время уже прошло: %s", sm[1]+" "+fmt.Sprintf("%02d:%02d", h, m))
					}
					res.At = &at
					res.DateOnly = false
					rest, err = applyTimedDuration(&res, afterTime, at, loc)
					if err != nil {
						return Result{}, err
					}
				}
			}
		}
		if res.At == nil {
			at := baseDate.UTC()
			res.At = &at
			res.DateOnly = true
			var err error
			rest, err = applyAllDayDuration(&res, rest, at, loc)
			if err != nil {
				return Result{}, err
			}
		}
		title, err := cleanTitle(rest)
		if err != nil {
			return Result{}, err
		}
		res.Title = title
		return res, nil
	}

	// Date expressions: DD.MM[.YYYY], YYYY-MM-DD or weekday name.
	var (
		baseDate      time.Time
		rest          string
		parsedDate    bool
		yearSpecified bool
		isWeekday     bool
	)
	if sm := reDateDot.FindStringSubmatch(s); sm != nil {
		d, _ := strconv.Atoi(sm[1])
		mo, _ := strconv.Atoi(sm[2])
		y := today.Year()
		if sm[3] != "" {
			y, _ = strconv.Atoi(sm[3])
			yearSpecified = true
		}
		bd, ok := validDate(y, mo, d, loc)
		if !ok {
			return Result{}, fmt.Errorf("некорректная дата: %s", strings.TrimSpace(sm[0]))
		}
		baseDate = bd
		rest = s[len(sm[0]):]
		parsedDate = true
	} else if sm := reDateISO.FindStringSubmatch(s); sm != nil {
		y, _ := strconv.Atoi(sm[1])
		mo, _ := strconv.Atoi(sm[2])
		d, _ := strconv.Atoi(sm[3])
		bd, ok := validDate(y, mo, d, loc)
		if !ok {
			return Result{}, fmt.Errorf("некорректная дата: %s", strings.TrimSpace(sm[0]))
		}
		baseDate = bd
		rest = s[len(sm[0]):]
		parsedDate = true
		yearSpecified = true
	} else if sm := reWeekday.FindStringSubmatch(s); sm != nil {
		wd, ok := weekdayOf(strings.ToLower(sm[1]))
		if !ok {
			return Result{}, fmt.Errorf("не понял день недели: %s", sm[1])
		}
		daysAhead := (int(wd) - int(today.Weekday()) + 7) % 7
		baseDate = time.Date(today.Year(), today.Month(), today.Day()+daysAhead, 0, 0, 0, 0, loc)
		rest = s[len(sm[0]):]
		parsedDate = true
		isWeekday = true
	}

	if parsedDate {
		if all := reAllDay.FindString(rest); all != "" {
			res.AllDay = true
			rest = rest[len(all):]
		}
		if !res.AllDay {
			if sh, smin, eh, emin, after, ok, err := parseTimeRange(rest); err != nil {
				return Result{}, err
			} else if ok {
				at := atLocal(baseDate, sh, smin, loc)
				end := atLocal(baseDate, eh, emin, loc)
				if isWeekday && baseDate.Equal(today) && !at.After(now) {
					baseDate = baseDate.AddDate(0, 0, 7)
					at = atLocal(baseDate, sh, smin, loc)
					end = atLocal(baseDate, eh, emin, loc)
				}
				if !isWeekday && !yearSpecified && !at.After(now) {
					nd, _, ok := nextValidDate(baseDate.Year(), int(baseDate.Month()), baseDate.Day(), loc)
					if !ok {
						return Result{}, fmt.Errorf("некорректная дата: %s", strings.TrimSpace(s))
					}
					at = atLocal(nd, sh, smin, loc)
					end = atLocal(nd, eh, emin, loc)
				}
				if !end.After(at) {
					return Result{}, fmt.Errorf("время окончания должно быть позже начала")
				}
				rest = after
				res.At = &at
				res.EndAt = &end
				res.DateOnly = false
			} else {
				h, m, afterTime, hasTime, err := parseClock(rest)
				if err != nil {
					return Result{}, err
				}
				if hasTime {
					at := atLocal(baseDate, h, m, loc)
					if isWeekday && baseDate.Equal(today) && !at.After(now) {
						// Today's weekday with a passed time means next week.
						baseDate = baseDate.AddDate(0, 0, 7)
						at = atLocal(baseDate, h, m, loc)
					}
					if !isWeekday && !yearSpecified && !at.After(now) {
						// No year given and the moment is already past: next valid year.
						nd, _, ok := nextValidDate(baseDate.Year(), int(baseDate.Month()), baseDate.Day(), loc)
						if !ok {
							return Result{}, fmt.Errorf("некорректная дата: %s", strings.TrimSpace(s))
						}
						at = atLocal(nd, h, m, loc)
					}
					res.At = &at
					res.DateOnly = false
					rest, err = applyTimedDuration(&res, afterTime, at, loc)
					if err != nil {
						return Result{}, err
					}
				}
			}
		}
		if res.At == nil {
			at := baseDate.UTC()
			if !isWeekday && !yearSpecified && baseDate.Before(today) {
				nd, _, ok := nextValidDate(baseDate.Year(), int(baseDate.Month()), baseDate.Day(), loc)
				if !ok {
					return Result{}, fmt.Errorf("некорректная дата: %s", strings.TrimSpace(s))
				}
				at = nd.UTC()
			}
			res.At = &at
			res.DateOnly = true
			var err error
			rest, err = applyAllDayDuration(&res, rest, at, loc)
			if err != nil {
				return Result{}, err
			}
		}
		title, err := cleanTitle(rest)
		if err != nil {
			return Result{}, err
		}
		res.Title = title
		return res, nil
	}

	// Time range without a date: "10:00–11:30 врач".
	if sh, smin, eh, emin, after, ok, err := parseTimeRange(s); err != nil {
		return Result{}, err
	} else if ok {
		baseDate := today
		at := atLocal(baseDate, sh, smin, loc)
		if !at.After(now) {
			baseDate = today.AddDate(0, 0, 1)
			at = atLocal(baseDate, sh, smin, loc)
		}
		end := atLocal(baseDate, eh, emin, loc)
		title, err := cleanTitle(after)
		if err != nil {
			return Result{}, err
		}
		res.Title = title
		res.At = &at
		res.EndAt = &end
		res.DateOnly = false
		return res, nil
	}

	// Time only: "в 18:00 ...".
	if h, m, afterTime, hasTime, err := parseClock(s); err != nil {
		return Result{}, err
	} else if hasTime {
		at := atLocal(today, h, m, loc)
		if !at.After(now) {
			at = atLocal(today.AddDate(0, 0, 1), h, m, loc)
		}
		res.At = &at
		res.DateOnly = false
		rest, err := applyTimedDuration(&res, afterTime, at, loc)
		if err != nil {
			return Result{}, err
		}
		title, err := cleanTitle(rest)
		if err != nil {
			return Result{}, err
		}
		res.Title = title
		return res, nil
	}

	// Trailing time: "зарядка 09:00" or "зарядка в 09:00".
	if sm := reTrailingTime.FindStringSubmatch(s); sm != nil {
		h, _ := strconv.Atoi(sm[2])
		m, _ := strconv.Atoi(sm[3])
		if h > 23 || m > 59 {
			return Result{}, fmt.Errorf("некорректное время: %s", sm[2]+":"+sm[3])
		}
		title, err := cleanTitle(sm[1])
		if err != nil {
			return Result{}, err
		}
		at := atLocal(today, h, m, loc)
		if !at.After(now) {
			at = atLocal(today.AddDate(0, 0, 1), h, m, loc)
		}
		res.Title = title
		res.At = &at
		res.DateOnly = false
		return res, nil
	}

	title, err := cleanTitle(s)
	if err != nil {
		return Result{}, err
	}
	res.Title = title
	return res, nil
}

func weekdayOf(s string) (time.Weekday, bool) {
	switch s {
	case "понедельник", "пн":
		return time.Monday, true
	case "вторник", "вт":
		return time.Tuesday, true
	case "среду", "среда", "ср":
		return time.Wednesday, true
	case "четверг", "чт":
		return time.Thursday, true
	case "пятницу", "пятница", "пт":
		return time.Friday, true
	case "субботу", "суббота", "сб":
		return time.Saturday, true
	case "воскресенье", "вс":
		return time.Sunday, true
	}
	return 0, false
}
