package cli

import (
	"net/mail"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	P "github.com/IBM/fp-go/v2/predicate"
	S "github.com/IBM/fp-go/v2/string"
)

// The validators in this file check flags that only create-strains has.

var validProperty = F.Pipe1(S.IsEmpty, P.Or(nonblank))

// ValidateProperty accepts the stock service default or a property name.
func ValidateProperty(value string) error {
	return checkString(value, validProperty, "invalid strain property")
}

// ValidateDepositor checks the stock depositor address.
func ValidateDepositor(value string) error {
	return F.Pipe2(value, E.Eitherize1(mail.ParseAddress), E.ToError[*mail.Address])
}
