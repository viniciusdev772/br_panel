package mailserver

import (
	"encoding/json"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/mailserver/mailservertest"
)

func fmtJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// fakeStalwart adapts the shared fake to the helpers the tests of this package read.
type fakeStalwart struct {
	*mailservertest.Fake
	t       *testing.T
	singles map[string]object
	srvURL  string
}

func newFake(t *testing.T) *fakeStalwart {
	t.Helper()
	m := mailservertest.New(t)
	f := &fakeStalwart{Fake: m, t: t, singles: map[string]object{}, srvURL: m.URL()}
	for k, v := range m.Singles {
		f.singles[k] = object(v)
	}
	return f
}

func (f *fakeStalwart) client() *Client {
	c, err := New(f.srvURL, f.User, f.Password, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fakeStalwart) byName(typ, name string) object  { return object(f.ByName(typ, name)) }
func (f *fakeStalwart) count(typ string) int            { return f.Count(typ) }
func (f *fakeStalwart) requests() []string              { return f.Requests() }
func (f *fakeStalwart) add(typ string, o object) string { return f.Add(typ, o) }
