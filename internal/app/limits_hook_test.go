package app

import (
	"reflect"
	"unsafe"

	"fold/internal/ratelimit"
)

// LimiterKeys is every key every one of the app's limiters is counting,
// for the tests outside the package.
func (a *App) LimiterKeys() []string {
	var out []string
	v := reflect.ValueOf(&a.limits).Elem()
	for i := range v.NumField() {
		f := v.Field(i)
		if l, ok := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Interface().(*ratelimit.Limiter); ok {
			out = append(out, l.Keys()...)
		}
	}
	return out
}
