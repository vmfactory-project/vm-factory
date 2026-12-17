package ui

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"vmfactory/launcher/internal/deploy"
)

func TestAutoQuitDue(t *testing.T) {
	s := New(&deploy.Env{}, func() map[string]string { return map[string]string{} })
	if s.AutoQuitDue(time.Minute, time.Second) {
		t.Fatal("arrêt avant toute ouverture de la page")
	}
	h0 := s.Handler()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.Host = "127.0.0.1:1"; h0.ServeHTTP(w, r) })
	req := httptest.NewRequest("GET", "/api/ping", nil)
	req.Header.Set("X-Token", s.Token)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if s.AutoQuitDue(time.Minute, time.Second) {
		t.Fatal("arrêt alors que la page vient d'écrire")
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/bye?t=mauvais", nil))
	time.Sleep(20 * time.Millisecond)
	if s.AutoQuitDue(time.Minute, 10*time.Millisecond) {
		t.Fatal("au revoir sans jeton accepté")
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/bye?t="+s.Token, nil))
	time.Sleep(20 * time.Millisecond)
	if !s.AutoQuitDue(time.Minute, 10*time.Millisecond) {
		t.Fatal("pas d'arrêt après fermeture de la page")
	}
	j := s.newJob()
	if s.AutoQuitDue(time.Minute, 10*time.Millisecond) {
		t.Fatal("arrêt pendant une tâche")
	}
	j.Done = true
	h.ServeHTTP(httptest.NewRecorder(), req) // page rouverte (actualisation) : plus d'arrêt
	if s.AutoQuitDue(time.Minute, 10*time.Millisecond) {
		t.Fatal("arrêt après réouverture")
	}
}
