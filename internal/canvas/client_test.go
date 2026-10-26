package canvas

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestListFollowsPagination(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("page") == "" {
			next := srv.URL + "/api/v1/courses/1/pages?page=2&per_page=100"
			w.Header().Set("Link", fmt.Sprintf(`<%s>; rel="current",<%s>; rel="next"`, srv.URL+r.URL.String(), next))
			fmt.Fprint(w, `[{"page_id": 1}]`)
			return
		}
		fmt.Fprint(w, `[{"page_id": 2}]`)
	}))
	defer srv.Close()

	objs, err := New(srv.URL, "secret").List(context.Background(), "/api/v1/courses/1/pages")
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 2 || fmt.Sprint(objs[1]["page_id"]) != "2" {
		t.Errorf("objs = %v", objs)
	}
}

func TestListRefusesOffHostLinks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<https://evil.example/api/v1/x>; rel="next"`)
		fmt.Fprint(w, `[]`)
	}))
	defer srv.Close()

	if _, err := New(srv.URL, "secret").List(context.Background(), "/api/v1/courses/1/pages"); err == nil {
		t.Error("expected an error for an off-host pagination link")
	}
}
