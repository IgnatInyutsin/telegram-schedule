package parser

import "testing"

func TestParseRelativeMonthsClampsToMonthEnd(t *testing.T) {
	loc := testLoc(t)
	now := at(t, 2027, 1, 31, 12, 0)
	r, err := Parse("через 1 месяц отчёт", now, loc)
	if err != nil {
		t.Fatal(err)
	}
	if r.At == nil || !r.At.Equal(at(t, 2027, 2, 28, 12, 0)) {
		t.Fatalf("+1 month from Jan 31 = %v, want Feb 28", r.At)
	}
	r, err = Parse("через 2 месяца отчёт", now, loc)
	if err != nil {
		t.Fatal(err)
	}
	if r.At == nil || !r.At.Equal(at(t, 2027, 3, 31, 12, 0)) {
		t.Fatalf("+2 months from Jan 31 = %v, want Mar 31", r.At)
	}
}

func TestParseLeapDayRolloverUsesNextValidYear(t *testing.T) {
	loc := testLoc(t)
	now := at(t, 2028, 3, 1, 10, 0)
	r, err := Parse("29.02 10:00 врач", now, loc)
	if err != nil {
		t.Fatal(err)
	}
	if r.At == nil || !r.At.Equal(at(t, 2032, 2, 29, 10, 0)) {
		t.Fatalf("29.02 after leap day = %v, want 2032-02-29 10:00", r.At)
	}
	r, err = Parse("29.02–01.03 отпуск", now, loc)
	if err != nil {
		t.Fatal(err)
	}
	if r.At == nil || !r.At.Equal(at(t, 2032, 2, 29, 0, 0)) || r.EndAt == nil || !r.EndAt.Equal(at(t, 2032, 3, 2, 0, 0)) {
		t.Fatalf("all-day leap range = %+v", r)
	}
	// Explicitly past year remains accepted as a literal date.
	if _, err := Parse("29.02 10:00 врач", at(t, 2029, 3, 1, 10, 0), loc); err == nil {
		t.Fatal("expected error for 29.02 in a non-leap current year")
	}
}
