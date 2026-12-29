package identity

import "regexp"

var ValidIdem = regexp.MustCompile("^[A-Za-z0-9._:-]{1,128}$").MatchString
