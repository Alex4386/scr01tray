package mhs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIdentify(t *testing.T) {
	serve := func(status int, body string) *httptest.Server {
		return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/_get/mhs/public" || r.Method != http.MethodPost {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	scr01 := serve(200, `{"sys:model_name:s":"SCR01","result":"ok"}`)
	defer scr01.Close()
	if ok, err := Identify(ctx, scr01.URL); !ok || err != nil {
		t.Errorf("SCR01: %v %v", ok, err)
	}

	other := serve(200, `{"hello":"world"}`)
	defer other.Close()
	if ok, err := Identify(ctx, other.URL); ok || err != nil {
		t.Errorf("other JSON: %v %v", ok, err)
	}

	missing := serve(404, `not found`)
	defer missing.Close()
	if ok, err := Identify(ctx, missing.URL); ok || err != nil {
		t.Errorf("404: %v %v", ok, err)
	}

	closed := serve(200, `{}`)
	url := closed.URL
	closed.Close()
	if ok, err := Identify(ctx, url); ok || err == nil {
		t.Errorf("closed: %v %v", ok, err)
	}
}
