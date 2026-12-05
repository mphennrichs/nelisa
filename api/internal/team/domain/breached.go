package domain

import (
	_ "embed"
	"strings"
	"sync"
)

// 100k-most-used-passwords-NCSC.txt do SecLists, só as de 8+ caracteres; embutida para não depender de serviço externo (licença em breached_passwords.LICENSE).
//
//go:embed breached_passwords.txt
var breachedList string

// Em minúsculas: "PASSWORD1" é tão adivinhável quanto "password1".
var breachedSet = sync.OnceValue(func() map[string]struct{} {
	lines := strings.Split(breachedList, "\n")
	set := make(map[string]struct{}, len(lines))
	for _, l := range lines {
		if l != "" {
			set[strings.ToLower(l)] = struct{}{}
		}
	}
	return set
})

func breached(plain string) bool {
	_, ok := breachedSet()[strings.ToLower(plain)]
	return ok
}
