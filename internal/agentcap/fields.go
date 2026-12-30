package agentcap

import (
	"reflect"
	"strings"
	"sync"
)

// The structs carrying capability versions live in packages this leaf cannot
// import, so their integer fields are addressed by JSON name.
var fieldIndex sync.Map // reflect.Type -> map[string]int

func intFields(t reflect.Type) map[string]int {
	if cached, ok := fieldIndex.Load(t); ok {
		return cached.(map[string]int)
	}
	index := map[string]int{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.IsExported() && f.Type.Kind() == reflect.Int && name != "" && name != "-" {
			index[name] = i
		}
	}
	fieldIndex.Store(t, index)
	return index
}

// Field returns the int field of *record whose JSON name is name, or nil when
// record is not a pointer to a struct with such a field.
func Field(record any, name string) *int {
	v := reflect.ValueOf(record)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return nil
	}
	i, ok := intFields(v.Elem().Type())[name]
	if !ok {
		return nil
	}
	return v.Elem().Field(i).Addr().Interface().(*int)
}

func mustField(record any, name string) *int {
	p := Field(record, name)
	if p == nil {
		panic("agentcap: no int field " + name)
	}
	return p
}

// Reported returns the version of c found in a pointer to a struct carrying
// heartbeat diagnostics; zero when the capability is not reported there.
func Reported(diagnostics any, c *Capability) int {
	if p := Field(diagnostics, c.Diagnostics); p != nil {
		return *p
	}
	return 0
}
