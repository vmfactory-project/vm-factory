package serveur

// OpenLocal : serveur VM Factory intégré au lanceur (« Depuis ce PC »). Même code que vmf-serveur, sans adresse d'écoute
// ni connexion : le lanceur lui passe directement les demandes de sa page, déjà protégées par son jeton et limitées à
// 127.0.0.1. Les serveurs Proxmox et leurs jetons restent dans dir, sur ce PC.
func OpenLocal(dir string) (*Server, []error) {
	if err := EnsureDataDir(dir); err != nil {
		return nil, []error{err}
	}
	accounts, err := OpenAccounts(dir)
	if err != nil {
		return nil, []error{err}
	}
	servers, errs := LoadServers(dir)
	s := &Server{Accounts: accounts, Sessions: NewSessions(SessionIdle, SessionMax), Servers: servers, Jobs: NewJobs(),
		Version: PageVersion, DataDir: dir, NoLogin: true}
	s.StartAuditLoop(AuditEvery)
	return s, errs
}

// Running : une opération (création, suppression, mise à jour…) est-elle en cours ? Le lanceur ne se ferme pas avant.
func (j *Jobs) Running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, x := range j.list {
		if x.State == "en_cours" {
			return true
		}
	}
	return false
}
