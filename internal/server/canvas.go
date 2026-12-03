package server

import (
	"strings"
)

type badge struct{ Text, Class string }

var appBadges = []struct {
	Prefix string
	B      badge
}{
	{"Node", badge{"JS", "b-js"}}, {"Go", badge{"Go", "b-go"}}, {"Python", badge{"Py", "b-py"}},
	{"Ruby", badge{"Rb", "b-rb"}}, {"Rust", badge{"Rs", "b-rs"}}, {"PHP", badge{"PHP", "b-php"}},
	{"Site", badge{"Ht", "b-ht"}},
}

func appBadge(kind string) badge {
	for _, b := range appBadges {
		if strings.HasPrefix(kind, b.Prefix) {
			return b.B
		}
	}
	return badge{"App", "b-app"}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for ; n > 0; n /= 10 {
		i--
		b[i] = byte('0' + n%10)
	}
	return string(b[i:])
}
