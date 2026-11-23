package user

import (
	"errors"
	"regexp"
	"strings"
)

// ErrInvalidPhone means the input is not a Vietnamese mobile number.
var ErrInvalidPhone = errors.New("user: invalid phone")

// Vietnamese mobile subscriber numbers: 9 digits starting with 3, 5, 7, 8 or 9.
var subscriber = regexp.MustCompile(`^[35789][0-9]{8}$`)

// NormalizePhone turns "0912345678", "912345678", "84912345678" or
// "+84 912 345 678" into "+84912345678" (AUTH-1.1).
func NormalizePhone(in string) (string, error) {
	s := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '.', '-', '(', ')', '\t':
			return -1
		}
		return r
	}, strings.TrimSpace(in))
	switch {
	case strings.HasPrefix(s, "+84"):
		s = s[3:]
	case strings.HasPrefix(s, "84") && len(s) == 11:
		s = s[2:]
	case strings.HasPrefix(s, "0") && len(s) == 10:
		s = s[1:]
	}
	if !subscriber.MatchString(s) {
		return "", ErrInvalidPhone
	}
	return "+84" + s, nil
}
