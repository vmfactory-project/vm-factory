package ui

import "testing"

func TestRunningJob(t *testing.T) {
	s := &Server{jobs: map[string]*Job{}}
	if s.runningJob() != nil {
		t.Fatal("aucune tâche : nil attendu")
	}
	s.jobs["a"] = &Job{ID: "a", Kind: "script"}                                        // ajout de logiciel : ignoré
	s.jobs["b"] = &Job{ID: "b", Done: true, Names: []string{"old"}}                    // terminée : ignorée
	s.jobs["c"] = &Job{ID: "c", Names: []string{"debiancli1"}, Recreate: "debiancli1"} // création en cours
	j := s.runningJob()
	if j == nil || j["id"] != "c" || j["recreate"] != "debiancli1" || len(j["names"].([]string)) != 1 {
		t.Fatalf("création en cours mal retrouvée : %v", j)
	}
}
