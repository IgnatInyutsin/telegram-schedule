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
)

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
			at = nowLocal.AddDate(0, n, 0).UTC()
		default:
			return Result{}, fmt.Errorf("не понял срок: %s", sm[2])
		}
		title, err := cleanTitle(s[len(sm[0]):])
		if err != nil {
			return Result{}, err
		}
		res.Title = title
		res.At = &at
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
		h, m, afterTime, hasTime, err := parseClock(rest)
		if err != nil {
			return Result{}, err
		}
		if hasTime && !res.AllDay {
			at := atLocal(baseDate, h, m, loc)
			if !at.After(now) && word == "сегодня" {
				return Result{}, fmt.Errorf("время уже прошло: %s", sm[1]+" "+fmt.Sprintf("%02d:%02d", h, m))
			}
			rest = afterTime
			res.At = &at
			res.DateOnly = false
		} else {
			at := baseDate.UTC()
			res.At = &at
			res.DateOnly = true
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
		h, m, afterTime, hasTime, err := parseClock(rest)
		if err != nil {
			return Result{}, err
		}
		if hasTime && !res.AllDay {
			at := atLocal(baseDate, h, m, loc)
			if isWeekday && baseDate.Equal(today) && !at.After(now) {
				// Today's weekday with a passed time means next week.
				baseDate = baseDate.AddDate(0, 0, 7)
				at = atLocal(baseDate, h, m, loc)
			}
			if !isWeekday && !yearSpecified && !at.After(now) {
				// No year given and the moment is already past: next year.
				at = atLocal(time.Date(baseDate.Year()+1, baseDate.Month(), baseDate.Day(), 0, 0, 0, 0, loc), h, m, loc)
			}
			rest = afterTime
			res.At = &at
			res.DateOnly = false
		} else {
			at := baseDate.UTC()
			if !isWeekday && !yearSpecified && baseDate.Before(today) {
				at = time.Date(baseDate.Year()+1, baseDate.Month(), baseDate.Day(), 0, 0, 0, 0, loc).UTC()
			}
			res.At = &at
			res.DateOnly = true
		}
		title, err := cleanTitle(rest)
		if err != nil {
			return Result{}, err
		}
		res.Title = title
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
		title, err := cleanTitle(afterTime)
		if err != nil {
			return Result{}, err
		}
		res.Title = title
		res.At = &at
		res.DateOnly = false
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
