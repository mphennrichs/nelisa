package domain

import (
	_ "embed"
	"strings"
	"sync"
)

// breachedList são as senhas de 8 caracteres ou mais entre as 100 mil mais
// vistas em vazamentos (lista do NCSC sobre o Have I Been Pwned, via
// SecLists; licença em breached_passwords.LICENSE). Embutida para que a
// checagem não dependa de serviço externo.
//
//go:embed breached_passwords.txt
var breachedList string

var breachedSet = sync.OnceValue(func() map[string]struct{} {
	lines := strings.Split(breachedList, "\n")
	set := make(map[string]struct{}, len(lines))
	for _, l := range lines {
		if l != "" {
			set[l] = struct{}{}
		}
	}
	return set
})

// breached diz se a senha está na lista, também ignorando maiúsculas:
// "PASSWORD1" é tão adivinhável quanto "password1".
func breached(plain string) bool {
	set := breachedSet()
	if _, ok := set[plain]; ok {
		return true
	}
	_, ok := set[strings.ToLower(plain)]
	return ok
}
