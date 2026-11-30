package domain

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

var hoursAndMinutesRegexp = regexp.MustCompile(HoursAndMinutesPattern)

// ParsePartyDeadline parses a party deadline written in hours and minutes.
func ParsePartyDeadline(value string) (time.Duration, error) {
	deadline, ok := parseHoursAndMinutes(value)
	if !ok {
		return 0, fmt.Errorf("party deadline %q: use hours and minutes, like 15m, 2h or 1h30m", value)
	}
	if deadline < MinPartyDeadline || deadline > MaxPartyDeadline {
		return 0, fmt.Errorf("party deadline %q: must be from %s", value, PartyDeadlineRangeText)
	}
	return deadline, nil
}

// ParseAuthorCacheTTL parses the author cache lifetime written in hours and minutes.
func ParseAuthorCacheTTL(value string) (time.Duration, error) {
	ttl, ok := parseHoursAndMinutes(value)
	if !ok {
		return 0, fmt.Errorf("author cache ttl %q: use hours and minutes, like 1m, 2h or 1h30m, from %s", value, AuthorCacheTTLRangeText)
	}
	if ttl < MinAuthorCacheTTL || ttl > MaxAuthorCacheTTL {
		return 0, fmt.Errorf("author cache ttl %q: must be from %s", value, AuthorCacheTTLRangeText)
	}
	return ttl, nil
}

func parseHoursAndMinutes(value string) (time.Duration, bool) {
	if value == "" || !hoursAndMinutesRegexp.MatchString(value) {
		return 0, false
	}
	duration, err := time.ParseDuration(value)
	return duration, err == nil
}

// ParsePartyReviewers parses a party cap written as a whole number.
func ParsePartyReviewers(value string) (int, error) {
	reviewers, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("party reviewers %q: must be a whole number of %d or more", value, MinPartyReviewers)
	}
	if err := ValidatePartyReviewers(reviewers); err != nil {
		return 0, err
	}
	return reviewers, nil
}

// ValidatePartyReviewers checks that a party needs at least MinPartyReviewers reviewers.
func ValidatePartyReviewers(value int) error {
	if value < MinPartyReviewers {
		return fmt.Errorf("party reviewers %d: must be %d or more", value, MinPartyReviewers)
	}
	return nil
}
