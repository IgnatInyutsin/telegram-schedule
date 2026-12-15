package parser

import (
	"strings"
	"testing"
	"time"
)

func testLoc(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func at(t *testing.T, y int, mo time.Month, d, h, mi int) time.Time {
	t.Helper()
	return time.Date(y, mo, d, h, mi, 0, 0, testLoc(t)).UTC()
}

func TestParseDatesAndTimes(t *testing.T) {
	loc := testLoc(t)
	now := at(t, 2026, 12, 14, 10, 0) // Monday
	{
		r, err := Parse("завтра 10:00 врач", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "врач" || r.At == nil || !r.At.Equal(at(t, 2026, 12, 15, 10, 0)) || r.DateOnly || r.Repeat != "" {
			t.Fatalf("tomorrow 10:00 = %+v", r)
		}
	}
	{
		r, err := Parse("сегодня в 18:30 позвонить маме", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "позвонить маме" || r.At == nil || !r.At.Equal(at(t, 2026, 12, 14, 18, 30)) || r.DateOnly {
			t.Fatalf("today = %+v", r)
		}
	}
	{
		r, err := Parse("послезавтра, к 09:05, зарядка", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "зарядка" || r.At == nil || !r.At.Equal(at(t, 2026, 12, 16, 9, 5)) {
			t.Fatalf("day after tomorrow = %+v", r)
		}
	}
	{
		r, err := Parse("завтра врач", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "врач" || r.At == nil || !r.At.Equal(at(t, 2026, 12, 15, 0, 0)) || !r.DateOnly {
			t.Fatalf("date-only tomorrow = %+v", r)
		}
	}
	{
		r, err := Parse("20.12 18:00 созвон", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "созвон" || r.At == nil || !r.At.Equal(at(t, 2026, 12, 20, 18, 0)) || r.DateOnly {
			t.Fatalf("dot date = %+v", r)
		}
	}
	{
		r, err := Parse("20.12.2027 18:00 созвон", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.At == nil || !r.At.Equal(at(t, 2027, 12, 20, 18, 0)) {
			t.Fatalf("dot date with year = %+v", r)
		}
	}
	{
		r, err := Parse("2026-12-20 18:00 созвон", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.At == nil || !r.At.Equal(at(t, 2026, 12, 20, 18, 0)) || r.DateOnly || r.Title != "созвон" {
			t.Fatalf("iso date = %+v", r)
		}
	}
	{
		r, err := Parse("20.12 весь день отпуск", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "отпуск" || r.At == nil || !r.At.Equal(at(t, 2026, 12, 20, 0, 0)) || !r.DateOnly || !r.AllDay {
			t.Fatalf("all-day = %+v", r)
		}
	}
	{
		// No year given and the date is already past this year: next year.
		r, err := Parse("05.01 12:00 ёлка", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.At == nil || !r.At.Equal(at(t, 2027, 1, 5, 12, 0)) || r.Title != "ёлка" {
			t.Fatalf("next year = %+v", r)
		}
		r, err = Parse("05.01 ёлка", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.At == nil || !r.At.Equal(at(t, 2027, 1, 5, 0, 0)) || !r.DateOnly {
			t.Fatalf("next year date-only = %+v", r)
		}
	}
	{
		// Date today in the past with omitted year rolls over, explicit year stays in the past.
		r, err := Parse("14.12.2026 09:00 x", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.At == nil || !r.At.Equal(at(t, 2026, 12, 14, 9, 0)) {
			t.Fatalf("explicit past year = %+v", r)
		}
	}
	{
		r, err := Parse("2026-12-14 x", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.At == nil || !r.At.Equal(at(t, 2026, 12, 14, 0, 0)) || !r.DateOnly {
			t.Fatalf("explicit today date-only = %+v", r)
		}
	}
}

func TestParseRelative(t *testing.T) {
	loc := testLoc(t)
	now := at(t, 2026, 12, 14, 10, 0)
	cases := []struct {
		in   string
		want time.Time
	}{
		{"через 30 минут выключить духовку", at(t, 2026, 12, 14, 10, 30)},
		{"через 2 часа позвонить", at(t, 2026, 12, 14, 12, 0)},
		{"через 3 дня отчёт", at(t, 2026, 12, 17, 10, 0)},
		{"через 2 недели отпуск", at(t, 2026, 12, 28, 10, 0)},
		{"через 1 месяц платёж", at(t, 2027, 1, 14, 10, 0)},
		{"через 1 день, важное", at(t, 2026, 12, 15, 10, 0)},
	}
	for _, tc := range cases {
		r, err := Parse(tc.in, now, loc)
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if r.At == nil || !r.At.Equal(tc.want) || r.DateOnly {
			t.Fatalf("%q = %+v, want at %v", tc.in, r, tc.want)
		}
	}
	r, err := Parse("через 30 минут выключить духовку", now, loc)
	if err != nil || r.Title != "выключить духовку" {
		t.Fatalf("relative title = %+v, %v", r, err)
	}
}

func TestParseWeekdaysAndTimeOnly(t *testing.T) {
	loc := testLoc(t)
	now := at(t, 2026, 12, 14, 10, 0) // Monday
	cases := []struct {
		in   string
		want time.Time
		date bool
	}{
		{"в пятницу 18:00 кино", at(t, 2026, 12, 18, 18, 0), false},
		{"в пн 18:00 планёрка", at(t, 2026, 12, 14, 18, 0), false},         // today, time still ahead
		{"в понедельник 09:00 планёрка", at(t, 2026, 12, 21, 9, 0), false}, // today's time passed -> next week
		{"в понедельник планёрка", at(t, 2026, 12, 14, 0, 0), true},
		{"вс 12:00 отдых", at(t, 2026, 12, 20, 12, 0), false},
		{"в 18:00 позвонить", at(t, 2026, 12, 14, 18, 0), false},
		{"в 09:00 зарядка", at(t, 2026, 12, 15, 9, 0), false}, // time passed -> tomorrow
		{"18:00 позвонить", at(t, 2026, 12, 14, 18, 0), false},
	}
	for _, tc := range cases {
		r, err := Parse(tc.in, now, loc)
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if r.At == nil || !r.At.Equal(tc.want) || r.DateOnly != tc.date || r.Title == "" {
			t.Fatalf("%q = %+v, want at %v dateOnly=%v", tc.in, r, tc.want, tc.date)
		}
	}
}

func TestParseRepeatAndTitle(t *testing.T) {
	loc := testLoc(t)
	now := at(t, 2026, 12, 14, 10, 0)
	cases := []struct {
		in     string
		repeat string
		want   time.Time
		title  string
	}{
		{"каждый день зарядка 09:00", "daily", at(t, 2026, 12, 15, 9, 0), "зарядка"},
		{"ежедневно витамины 12:00", "daily", at(t, 2026, 12, 14, 12, 0), "витамины"},
		{"еженедельно в пятницу 18:00 планёрка", "weekly", at(t, 2026, 12, 18, 18, 0), "планёрка"},
		{"каждый месяц 15.01 12:00 отчёт", "monthly", at(t, 2027, 1, 15, 12, 0), "отчёт"},
		{"ежегодно 20.12 10:00 день рождения", "yearly", at(t, 2026, 12, 20, 10, 0), "день рождения"},
	}
	for _, tc := range cases {
		r, err := Parse(tc.in, now, loc)
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if r.Repeat != tc.repeat || r.At == nil || !r.At.Equal(tc.want) || r.Title != tc.title {
			t.Fatalf("%q = %+v, want repeat=%s at=%v title=%q", tc.in, r, tc.repeat, tc.want, tc.title)
		}
	}
	// Without a time expression the whole phrase is the title.
	r, err := Parse("  купить хлеб  ", now, loc)
	if err != nil || r.Title != "купить хлеб" || r.At != nil || r.DateOnly || r.Repeat != "" {
		t.Fatalf("plain title = %+v, %v", r, err)
	}
	// Leading separators are stripped from the title.
	r, err = Parse("завтра 10:00 - врач", now, loc)
	if err != nil || r.Title != "врач" {
		t.Fatalf("separator title = %+v, %v", r, err)
	}
}

func TestParseEventRangesAndDuration(t *testing.T) {
	loc := testLoc(t)
	now := at(t, 2026, 12, 14, 10, 0) // Monday
	deref := func(p *time.Time) time.Time {
		if p == nil {
			t.Fatalf("expected time, got nil")
		}
		return *p
	}
	{
		r, err := Parse("завтра 10:00–11:30 врач", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "врач" || r.DateOnly || !deref(r.At).Equal(at(t, 2026, 12, 15, 10, 0)) || !deref(r.EndAt).Equal(at(t, 2026, 12, 15, 11, 30)) {
			t.Fatalf("dash range = %+v", r)
		}
	}
	{
		r, err := Parse("завтра с 10:00 до 11:30 врач", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "врач" || !deref(r.At).Equal(at(t, 2026, 12, 15, 10, 0)) || !deref(r.EndAt).Equal(at(t, 2026, 12, 15, 11, 30)) {
			t.Fatalf("s-do range = %+v", r)
		}
	}
	{
		r, err := Parse("20.12 18:00 до 20:00 созвон", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "созвон" || !deref(r.At).Equal(at(t, 2026, 12, 20, 18, 0)) || !deref(r.EndAt).Equal(at(t, 2026, 12, 20, 20, 0)) {
			t.Fatalf("date time range = %+v", r)
		}
	}
	{
		r, err := Parse("завтра в 10:00 на 1 час врач", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "врач" || !deref(r.At).Equal(at(t, 2026, 12, 15, 10, 0)) || !deref(r.EndAt).Equal(at(t, 2026, 12, 15, 11, 0)) {
			t.Fatalf("duration hours = %+v", r)
		}
	}
	{
		r, err := Parse("через 2 часа на 30 минут позвонить", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "позвонить" || !deref(r.At).Equal(at(t, 2026, 12, 14, 12, 0)) || !deref(r.EndAt).Equal(at(t, 2026, 12, 14, 12, 30)) {
			t.Fatalf("relative duration = %+v", r)
		}
	}
	{
		r, err := Parse("с 20.12 по 25.12 отпуск", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "отпуск" || !r.AllDay || !r.DateOnly || !deref(r.At).Equal(at(t, 2026, 12, 20, 0, 0)) || !deref(r.EndAt).Equal(at(t, 2026, 12, 26, 0, 0)) {
			t.Fatalf("all-day range = %+v", r)
		}
	}
	{
		r, err := Parse("20.12–25.12 отпуск", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "отпуск" || !r.AllDay || !deref(r.At).Equal(at(t, 2026, 12, 20, 0, 0)) || !deref(r.EndAt).Equal(at(t, 2026, 12, 26, 0, 0)) {
			t.Fatalf("dot all-day range = %+v", r)
		}
	}
	{
		r, err := Parse("завтра весь день на 2 дня конференция", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "конференция" || !r.AllDay || !deref(r.At).Equal(at(t, 2026, 12, 15, 0, 0)) || !deref(r.EndAt).Equal(at(t, 2026, 12, 17, 0, 0)) {
			t.Fatalf("all-day duration = %+v", r)
		}
	}
	{
		// Range across the New Year without explicit years.
		r, err := Parse("28.12–3.01 каникулы", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if !deref(r.At).Equal(at(t, 2026, 12, 28, 0, 0)) || !deref(r.EndAt).Equal(at(t, 2027, 1, 4, 0, 0)) {
			t.Fatalf("new year range = %+v", r)
		}
	}
	{
		r, err := Parse("11:00–12:00 планёрка", now, loc)
		if err != nil {
			t.Fatal(err)
		}
		if r.Title != "планёрка" || !deref(r.At).Equal(at(t, 2026, 12, 14, 11, 0)) || !deref(r.EndAt).Equal(at(t, 2026, 12, 14, 12, 0)) {
			t.Fatalf("time-only range = %+v", r)
		}
	}
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"завтра 11:00–10:00 врач", "позже начала"},
		{"завтра с 10:00 до 10:00 врач", "позже начала"},
		{"с 25.12 по 20.12 отпуск", "раньше"},
		{"завтра весь день на 2 часа конференция", "укажите время"},
		{"завтра на 0 минут врач", "больше нуля"},
	} {
		if _, err := Parse(tc.in, now, loc); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("Parse(%q) err = %v, want containing %q", tc.in, err, tc.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	loc := testLoc(t)
	now := at(t, 2026, 12, 14, 10, 0)
	cases := []struct {
		in   string
		want string
	}{
		{"", "не указан"},
		{"   ", "не указан"},
		{"завтра 10:00", "не указан"},
		{"сегодня 09:00 врач", "прошло"},
		{"сегодня 25:00 врач", "время"},
		{"завтра 12:99 врач", "время"},
		{"31.02 врач", "дата"},
		{"32.12 врач", "дата"},
		{"2026-13-01 врач", "дата"},
		{"ежедневно", "не указан"},
	}
	for _, tc := range cases {
		_, err := Parse(tc.in, now, loc)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("Parse(%q) err = %v, want containing %q", tc.in, err, tc.want)
		}
	}
}
