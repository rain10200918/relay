package billing

import (
	"github.com/google/uuid"
	"regexp"
	"strings"
	"unicode/utf8"
)

var validBeanAmount = regexp.MustCompile(`^[0-9]{1,15}([.][0-9]{1,6})?$`).MatchString

type Statement struct {
	Attempt  string `json:"attempt_id"`
	Debit    string `json:"debit"`
	Refund   string `json:"refund"`
	Revision int64  `json:"revision"`
	Source   string `json:"source"`
}

// Keep the amounts in decimal notation until PostgreSQL validates the cumulative totals.
func (s Statement) Valid() bool {
	return uuid.Validate(s.Attempt) == nil && validBeanAmount(s.Debit) && validBeanAmount(s.Refund) && s.Revision > 0 && strings.TrimSpace(s.Source) != "" && utf8.RuneCountInString(s.Source) <= 192 && !strings.ContainsRune(s.Source, 0)
}
