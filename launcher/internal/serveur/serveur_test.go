package serveur

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"vmfactory/launcher/internal/fauxpve"
	"vmfactory/launcher/internal/pve"
)

// Vecteur de test officiel de PBKDF2-HMAC-SHA256 (RFC 7914, section 11).
func TestPBKDF2Vector(t *testing.T) {
	got := hex.EncodeToString(pbkdf2([]byte("passwd"), []byte("salt"), 1, 64))
	want := "55ac046e56e3089fec1691c22544b605f94185216dde0465e68b9d57c20dacbc" +
		"49ca9cccf179b645991664b39d77ef317c71b845b1e30bd509112041d3a19783"
	if got != want {
		t.Fatalf("PBKDF2 faux :\n%s\nattendu :\n%s", got, want)
	}
}

func TestPasswordHash(t *testing.T) {
	h, err := hashPassword("Un-Mot-De-Passe-Long")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h, "Un-Mot-De-Passe-Long") || !strings.HasPrefix(h, "pbkdf2-sha256$600000$") {
		t.Fatalf("empreinte inattendue : %s", h)
	}
	if !checkPassword("Un-Mot-De-Passe-Long", h) || checkPassword("un-mot-de-passe-long", h) {
		t.Fatal("vérification du mot de passe incorrecte")
	}
	h2, _ := hashPassword("Un-Mot-De-Passe-Long")
	if h == h2 {
		t.Fatal("même empreinte deux fois : le sel n'est pas aléatoire")
	}
}

func TestAccounts(t *testing.T) {
	dir := t.TempDir()
	a, err := OpenAccounts(dir)
	if err != nil || !a.Empty() {
		t.Fatalf("nouveau dossier : %v, vide=%v", err, a.Empty())
	}
	if a.Create("Admin", "douze-caracteres", true) == nil {
		t.Fatal("majuscule acceptée dans le nom")
	}
	if a.Create("admin", "trop-court", true) == nil {
		t.Fatal("mot de passe de moins de 12 caractères accepté")
	}
	if err := a.Create("admin", "douze-caracteres", true); err != nil {
		t.Fatal(err)
	}
	if a.Create("julien", "douze-caracteres", true) == nil {
		t.Fatal("second « premier compte » accepté")
	}
	st, _ := os.Stat(filepath.Join(dir, "comptes.json"))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("droits de comptes.json : %v (600 attendu)", st.Mode().Perm())
	}
	data, _ := os.ReadFile(filepath.Join(dir, "comptes.json"))
	if strings.Contains(string(data), "douze-caracteres") {
		t.Fatal("mot de passe enregistré en clair")
	}
	b, _ := OpenAccounts(dir) // relecture du fichier
	if b.Empty() || b.Check("admin", "douze-caracteres", "192.0.2.1") != nil {
		t.Fatal("compte perdu après relecture")
	}
}

func TestLockout(t *testing.T) {
	a, _ := OpenAccounts(t.TempDir())
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	if err := a.Create("admin", "douze-caracteres", true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxFailures; i++ {
		if err := a.Check("admin", "mauvais", "192.0.2.1"); err == nil || errors.Is(err, ErrLocked) {
			t.Fatalf("essai %d : %v", i+1, err)
		}
	}
	// Bloqué, même avec le bon mot de passe, et même depuis une autre adresse (blocage par compte)
	if err := a.Check("admin", "douze-caracteres", "192.0.2.1"); !errors.Is(err, ErrLocked) {
		t.Fatalf("pas de blocage : %v", err)
	}
	if err := a.Check("admin", "douze-caracteres", "192.0.2.2"); !errors.Is(err, ErrLocked) {
		t.Fatalf("blocage contourné en changeant d'adresse : %v", err)
	}
	now = now.Add(lockDuration + time.Second)
	if err := a.Check("admin", "douze-caracteres", "192.0.2.1"); err != nil {
		t.Fatalf("toujours bloqué après 15 minutes : %v", err)
	}
}

func TestSessions(t *testing.T) {
	s := NewSessions(time.Hour, 24*time.Hour)
	tok, err := s.Open("admin")
	if err != nil || len(tok) < 32 {
		t.Fatalf("jeton de session : %q %v", tok, err)
	}
	if acc, ok := s.Get(tok); !ok || acc != "admin" {
		t.Fatal("session introuvable")
	}
	s.Close(tok)
	if _, ok := s.Get(tok); ok {
		t.Fatal("session toujours valide après déconnexion")
	}
}

func TestCertificate(t *testing.T) {
	dir := t.TempDir()
	_, fp1, err := LoadOrCreateCert(dir, []string{"vmfactory.vmf.internal"})
	if err != nil {
		t.Fatal(err)
	}
	_, fp2, err := LoadOrCreateCert(dir, nil)
	if err != nil || fp1 != fp2 {
		t.Fatalf("certificat recréé au lieu d'être relu (%v)", err)
	}
	st, _ := os.Stat(filepath.Join(dir, "cle.pem"))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("droits de la clé privée : %v", st.Mode().Perm())
	}
}

// fakePVE minimal : répond comme un Proxmox avec une VM hors pool, une VM du pool et un modèle.
func fakePVE(t *testing.T) *httptest.Server {
	reply := func(w http.ResponseWriter, v interface{}) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": v})
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/api2/json") {
		case "/version":
			reply(w, map[string]string{"version": "9.2.24"})
		case "/cluster/resources":
			reply(w, []pve.Guest{
				{VMID: 100, Name: "service-perso", Status: "running"},
				{VMID: 8000, Name: "vmf-web", Pool: "vmfactory", Status: "stopped"},
				{VMID: 9001, Name: "vmf-debian", Pool: "vmfactory", Template: 1, Status: "stopped"},
			})
		case "/nodes/pve/status":
			reply(w, map[string]interface{}{"cpu": 0.1, "cpuinfo": map[string]int{"cpus": 4},
				"memory": map[string]int64{"total": 16 << 30, "used": 4 << 30}, "loadavg": []string{"0.1"}, "pveversion": "pve-manager/9.2.24/x"})
		case "/nodes/pve/tasks":
			reply(w, []interface{}{})
		default: // stockage : simule un droit manquant
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func newTestServer(t *testing.T) (*Server, http.Handler) {
	p := fakePVE(t)
	dir := t.TempDir()
	if err := EnsureDataDir(dir); err != nil {
		t.Fatal(err)
	}
	conf := strings.Join([]string{
		`nom = "Maison"`, `url = "` + p.URL + `"`, `node = "pve"`, `pool = "vmfactory"`, `iso_storage = "local"`,
		`token_id = "vmfactory@pve!serveur"`, `token_secret = "00000000-0000-0000-0000-000000000000"`,
		`fingerprint = "` + pve.Fingerprint(p.Certificate().Raw) + `"`, `wan_bridge = "vmbr0"`, `vmid_min = 8000`, `vmid_max = 8999`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "serveurs", "maison.toml"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	servers, errs := LoadServers(dir)
	if len(errs) > 0 || len(servers) != 1 {
		t.Fatalf("serveurs : %v %v", servers, errs)
	}
	acc, _ := OpenAccounts(dir)
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Servers: servers, Jobs: NewJobs(), Version: "test"}
	return s, s.Handler()
}

// call : une requête vers le serveur ; csrf = ajouter l'en-tête X-VMF.
func call(h http.Handler, method, path, body, cookie string, csrf bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.20:50000"
	if csrf {
		r.Header.Set("X-VMF", "1")
	}
	if cookie != "" {
		r.Header.Set("Cookie", cookieName+"="+cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func sessionOf(t *testing.T, w *httptest.ResponseRecorder) string {
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
				t.Fatalf("cookie mal protégé : %+v", c)
			}
			return c.Value
		}
	}
	t.Fatalf("pas de cookie de session (code %d : %s)", w.Code, w.Body.String())
	return ""
}

func TestServerFlow(t *testing.T) {
	_, h := newTestServer(t)

	// Page : en-têtes de sécurité
	w := call(h, "GET", "/", "", "", false)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'self'") || w.Header().Get("Strict-Transport-Security") == "" {
		t.Fatalf("page ou en-têtes de sécurité : %d %v", w.Code, w.Header())
	}
	for _, ext := range []string{`src="http`, `href="http`, `url(http`, "@import", `src="//`, `href="//`} {
		if strings.Contains(w.Body.String(), ext) {
			t.Fatalf("la page charge une ressource externe (%s)", ext)
		}
	}
	// Sans en-tête X-VMF : refusé (protection contre les requêtes forgées)
	if w := call(h, "POST", "/api/premier-compte", `{"nom":"admin","motDePasse":"douze-caracteres"}`, "", false); w.Code != http.StatusForbidden {
		t.Fatalf("requête sans X-VMF acceptée : %d", w.Code)
	}
	// Sans session : refusé
	if w := call(h, "GET", "/api/serveurs", "", "", true); w.Code != http.StatusUnauthorized {
		t.Fatalf("API accessible sans connexion : %d", w.Code)
	}
	// Premier lancement signalé, puis création du premier compte
	if w := call(h, "GET", "/api/etat", "", "", true); !strings.Contains(w.Body.String(), `"premierLancement":true`) {
		t.Fatalf("état : %s", w.Body.String())
	}
	if w := call(h, "GET", "/api/premier-compte", "", "", true); w.Code != http.StatusBadRequest {
		t.Fatalf("GET accepté pour créer un compte : %d", w.Code)
	}
	tok := sessionOf(t, call(h, "POST", "/api/premier-compte", `{"nom":"admin","motDePasse":"douze-caracteres"}`, "", true))
	if w := call(h, "POST", "/api/premier-compte", `{"nom":"pirate","motDePasse":"douze-caracteres"}`, "", true); w.Code != http.StatusBadRequest {
		t.Fatalf("second premier compte accepté : %d", w.Code)
	}
	// Serveurs : le jeton n'apparaît jamais
	w = call(h, "GET", "/api/serveurs", "", tok, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"joignable":true`) || strings.Contains(w.Body.String(), "00000000-0000") {
		t.Fatalf("serveurs : %d %s", w.Code, w.Body.String())
	}
	// Tableau de bord : seules les VM du pool, et le stockage en échec est signalé sans tout bloquer
	w = call(h, "GET", "/api/tableau?srv=maison", "", tok, true)
	var d struct {
		VMs     []vmRow  `json:"vms"`
		Modeles []vmRow  `json:"modeles"`
		Erreurs []string `json:"erreurs"`
		Noeud   *pve.NodeStatus
	}
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.VMs) != 1 || d.VMs[0].VMID != 8000 || len(d.Modeles) != 1 || d.Modeles[0].VMID != 9001 {
		t.Fatalf("VM affichées incorrectes : %s", w.Body.String())
	}
	if len(d.Erreurs) != 1 || !strings.HasPrefix(d.Erreurs[0], "stockage") || d.Noeud == nil || d.Noeud.CPUs != 4 {
		t.Fatalf("gestion des erreurs partielles : %s", w.Body.String())
	}
	if w := call(h, "GET", "/api/tableau?srv=inconnu", "", tok, true); w.Code != http.StatusNotFound {
		t.Fatalf("serveur inconnu : %d", w.Code)
	}
	// Déconnexion : la session ne vaut plus rien
	call(h, "POST", "/api/deconnexion", "{}", tok, true)
	if w := call(h, "GET", "/api/serveurs", "", tok, true); w.Code != http.StatusUnauthorized {
		t.Fatalf("session encore valide après déconnexion : %d", w.Code)
	}
	// Reconnexion, et mauvais mot de passe
	if w := call(h, "POST", "/api/connexion", `{"nom":"admin","motDePasse":"faux-mot-de-passe"}`, "", true); w.Code != http.StatusUnauthorized {
		t.Fatalf("mauvais mot de passe : %d", w.Code)
	}
	sessionOf(t, call(h, "POST", "/api/connexion", `{"nom":"admin","motDePasse":"douze-caracteres"}`, "", true))
}

func TestOwnTasks(t *testing.T) {
	cfg := pve.Config{TokenID: "vmfactory@pve!serveur", VMIDMin: 8000, VMIDMax: 8999}
	all := []pve.Task{
		{Type: "qmstart", ID: "100", User: "root@pam"},               // autre VM : cachée
		{Type: "qmclone", ID: "9001", User: "vmfactory@pve!serveur"}, // lancée par VM Factory
		{Type: "qmstop", ID: "8004", User: "root@pam"},               // VM de la plage
		{Type: "vzdump", ID: "", User: "root@pam"},                   // sauvegarde générale : cachée
	}
	got := ownTasks(all, cfg, 8)
	if len(got) != 2 || got[0].ID != "9001" || got[1].ID != "8004" {
		t.Fatalf("filtrage des tâches : %+v", got)
	}
	if len(ownTasks(all, cfg, 1)) != 1 {
		t.Fatal("limite non respectée")
	}
}

// La politique de sécurité n'autorise que le script de la page, par son empreinte.
func TestCSPScriptHash(t *testing.T) {
	if !strings.HasPrefix(pageScriptHash, "sha256-") || len(pageScriptHash) != len("sha256-")+44 {
		t.Fatalf("empreinte du script : %q", pageScriptHash)
	}
	w := httptest.NewRecorder()
	securityHeaders(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	csp := w.Header().Get("Content-Security-Policy")
	if strings.Contains(csp, "script-src 'self' 'unsafe-inline'") || !strings.Contains(csp, pageScriptHash) {
		t.Fatalf("CSP trop large : %s", csp)
	}
}

// Création, actions et garde-fous de l'étape 2b, contre le faux Proxmox « vivant ».
func TestCreateAndActions(t *testing.T) {
	fake := fauxpve.New("vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000")
	fake.AgentIP, fake.AgentDone = 0, 0
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	cfg := pve.Config{Name: "Démo", URL: ts.URL, Node: "pve", Pool: "vmfactory", ISOStorage: "local", VMStorage: "local-lvm",
		TokenID: "vmfactory@pve!demo", TokenSecret: "00000000-0000-0000-0000-000000000000",
		Fingerprint: pve.Fingerprint(ts.Certificate().Raw), WANBridge: "vmbr0", VMIDMin: 8000, VMIDMax: 8999}
	c := pve.New(cfg)
	c.Wait = time.Millisecond
	jobs := NewJobs()
	jobs.Poll, jobs.AgentWait = 5*time.Millisecond, 5*time.Second
	p := Proxmox{ID: "demo", Client: c}

	wait := func(job *Job) Job {
		for i := 0; i < 500; i++ {
			for _, x := range jobs.Snapshot("demo") {
				if x.ID == job.ID && x.State != "en_cours" {
					return x
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("travail %d jamais terminé", job.ID)
		return Job{}
	}

	ok := CreateRequest{Server: "demo", Template: 9001, Name: "test1", CPUs: 2, MemGB: 2, User: "alex", Domain: "maison.internal", Password: "exemple"}
	for _, bad := range []CreateRequest{
		func() CreateRequest { r := ok; r.Name = "Test_1"; return r }(),
		func() CreateRequest { r := ok; r.Password = ""; return r }(),
		func() CreateRequest { r := ok; r.Domain = ""; return r }(),                   // domaine obligatoire
		func() CreateRequest { r := ok; r.Domain = "maison"; return r }(),             // un seul mot
		func() CreateRequest { r := ok; r.Domain = "a b.internal"; return r }(),       // espace
		func() CreateRequest { r := ok; r.Domain = "x';rm -rf.internal"; return r }(), // injection dans lab.env
		func() CreateRequest { r := ok; r.Template = 9002; return r }(),               // pfSense : pas encore
		func() CreateRequest { r := ok; r.Template = 8000; return r }(),               // pas un modèle
		func() CreateRequest { r := ok; r.Name = "srv-web"; return r }(),              // vmf-srv-web existe déjà
	} {
		if _, err := jobs.Create(p, "admin", bad); err == nil {
			t.Errorf("demande invalide acceptée : %+v", bad)
		}
	}

	job, err := jobs.Create(p, "admin", ok)
	if err != nil {
		t.Fatal(err)
	}
	res := wait(job)
	if res.State != "ok" || res.VMID != 8003 { // 8002 est pris par une VM invisible : on passe au suivant
		t.Fatalf("création : %+v", res)
	}
	vm, _ := fake.Get(8003)
	if vm.Name != "vmf-test1" || vm.Pool != "vmfactory" || vm.Status != "running" {
		t.Fatalf("VM créée incorrecte : %+v", vm)
	}
	if fake.CDROM(8003) != "none,media=cdrom" || len(fake.ISOs()) != 0 {
		t.Fatalf("le CD (qui contient le mot de passe) n'a pas été retiré : %q %v", fake.CDROM(8003), fake.ISOs())
	}
	if !strings.Contains(res.Message, "alex@192.0.2.53") {
		t.Fatalf("message final : %q", res.Message)
	}

	// Garde-fous : jamais d'action sur une VM hors pool, ni sur un modèle
	for _, id := range []int{100, 9001} {
		if _, err := jobs.Action(p, "admin", id, "supprimer"); err == nil {
			t.Fatalf("action acceptée sur la VM %d", id)
		}
	}
	if _, ok := fake.Get(100); !ok {
		t.Fatal("la VM hors pool a disparu")
	}
	if _, err := jobs.Action(p, "admin", 8003, "formater"); err == nil {
		t.Fatal("action inconnue acceptée")
	}

	for _, step := range []struct{ action, state string }{{"arreter", "stopped"}, {"demarrer", "running"}} {
		job, err := jobs.Action(p, "admin", 8003, step.action)
		if err != nil {
			t.Fatal(err)
		}
		if r := wait(job); r.State != "ok" {
			t.Fatalf("%s : %+v", step.action, r)
		}
		if vm, _ := fake.Get(8003); vm.Status != step.state {
			t.Fatalf("%s : état %s", step.action, vm.Status)
		}
	}
	job, err = jobs.Action(p, "admin", 8003, "supprimer") // VM allumée : arrêtée puis supprimée
	if err != nil {
		t.Fatal(err)
	}
	if r := wait(job); r.State != "ok" {
		t.Fatalf("suppression : %+v", r)
	}
	if _, ok := fake.Get(8003); ok {
		t.Fatal("VM toujours présente après suppression")
	}
}

func TestFamily(t *testing.T) {
	for name, want := range map[string]string{"vmf-debian": "debian", "vmf-alma9": "redhat", "vmf-ubuntu-24": "ubuntu", "vmf-mint": "ubuntu", "vmf-debian-bureau": "debian", "vmf-modele-pfsense": "pfsense"} {
		if got, err := Family(name); err != nil || got != want {
			t.Errorf("%s : %q %v", name, got, err)
		}
	}
	for name, want := range map[string]bool{"vmf-debian": false, "vmf-alma": false, "vmf-debian-bureau": true, "vmf-mint": true, "vmf-debian-gui": true, "vmf-ubuntu-bureau": true, "vmf-guides": false} {
		if Desktop(name) != want {
			t.Errorf("%s : bureau = %v", name, !want)
		}
	}
	for _, name := range []string{"vmf-opnsense", "vmf-win2025"} {
		if _, err := Family(name); err == nil {
			t.Errorf("%s accepté", name)
		}
	}
}

// Le compte du modèle (user) doit être RENOMMÉ en celui choisi, avec le mot de passe choisi (bug du 14/12/2026 :
// compte choisi « francois » inutilisable car l'agent croyait qu'il existait déjà dans le modèle).
func TestLabCDAccount(t *testing.T) {
	r := CreateRequest{Name: "srv-web", CPUs: 1, MemGB: 1, User: "alex", Domain: "maison.internal", Password: "exemple"}
	v, _, err := labCD(r, "debian", "user", nil)
	if err != nil {
		t.Fatal(err)
	}
	env := string(v.ConfigFiles["lab.env"])
	for _, want := range []string{"LAB_USER='user'", "LAB_LOGIN_USER='alex'", "LAB_DOMAIN='maison.internal'", "LAB_ADMIN_PASSWORD='exemple'", "LAB_HOSTNAME='srv-web'"} {
		if !strings.Contains(env, want) {
			t.Errorf("lab.env sans %s :\n%s", want, env)
		}
	}
}

// Étape 2c : vérifier, ajouter puis retirer un serveur depuis la page.
func TestAddRemoveServer(t *testing.T) {
	s, h := newTestServer(t)
	s.DataDir = func() string { d := t.TempDir(); _ = EnsureDataDir(d); return d }()
	tok := sessionOf(t, call(h, "POST", "/api/premier-compte", `{"nom":"admin","motDePasse":"douze-caracteres"}`, "", true))

	fake := fauxpve.New("vmfactory@pve!serveur", "11111111-1111-1111-1111-111111111111")
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	fp := pve.Fingerprint(ts.Certificate().Raw)

	form := func(extra string) string {
		return `{"nom":"Atelier","url":"` + ts.URL + `","jeton":"vmfactory@pve!serveur","secret":"11111111-1111-1111-1111-111111111111"` + extra + `}`
	}
	// Vérifier : empreinte + découverte, sans le secret dans la réponse
	w := call(h, "POST", "/api/serveurs/verifier", form(""), tok, true)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, fp) || !strings.Contains(body, `"stockages_vm":["local-lvm"]`) ||
		!strings.Contains(body, `"ponts":["lab1","lab2","lab3","vmbr0","vmbr1"]`) || strings.Contains(body, "1111-1111") {
		t.Fatalf("vérification : %d %s", w.Code, body)
	}
	// Mauvais secret : l'empreinte est lue, l'erreur du jeton est signalée
	bad := strings.Replace(form(""), "11111111-1111-1111-1111-111111111111", "00000000-0000-0000-0000-000000000000", 1)
	if w := call(h, "POST", "/api/serveurs/verifier", bad, tok, true); !strings.Contains(w.Body.String(), `"erreur"`) || !strings.Contains(w.Body.String(), fp) {
		t.Fatalf("jeton refusé non signalé : %s", w.Body.String())
	}
	settings := `,"noeud":"pve","pool":"vmfactory","stockage_vm":"local-lvm","stockage_iso":"local","pont":"vmbr0","vmid_min":8000,"vmid_max":8999`
	// Ajouter avec une AUTRE empreinte : refusé (c'est tout l'intérêt de la comparaison)
	if w := call(h, "POST", "/api/serveurs/ajouter", form(settings+`,"empreinte":"AA:BB"`), tok, true); w.Code != 400 {
		t.Fatalf("empreinte fausse acceptée : %d %s", w.Code, w.Body.String())
	}
	w = call(h, "POST", "/api/serveurs/ajouter", form(settings+`,"empreinte":"`+fp+`","lecture_seule":true`), tok, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"atelier"`) {
		t.Fatalf("ajout : %d %s", w.Code, w.Body.String())
	}
	file := filepath.Join(s.DataDir, "serveurs", "atelier.toml")
	st, err := os.Stat(file)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("fichier du serveur : %v %v", err, st)
	}
	if cfg, err := pve.LoadConfig(file); err != nil || cfg.Name != "Atelier" || cfg.Fingerprint != fp || cfg.ModelUser != "user" || !cfg.ReadOnly {
		t.Fatalf("fichier relu : %+v %v", cfg, err)
	}
	if w := call(h, "GET", "/api/tableau?srv=atelier", "", tok, true); w.Code != 200 || !strings.Contains(w.Body.String(), "vmf-srv-web") || !strings.Contains(w.Body.String(), `"joignable":true`) {
		t.Fatalf("tableau du nouveau serveur : %d %s", w.Code, w.Body.String())
	}
	if w := call(h, "POST", "/api/serveurs/ajouter", form(settings+`,"empreinte":"`+fp+`"`), tok, true); w.Code != 400 {
		t.Fatalf("doublon accepté : %d", w.Code)
	}
	// Retirer : fichier supprimé, serveur absent de la liste, et aucune disposition gardée pour lui
	lay := s.layoutFile(LocalAccount, "atelier")
	_ = os.MkdirAll(filepath.Dir(lay), 0o700)
	_ = os.WriteFile(lay, []byte(`{}`), 0o600)
	if w := call(h, "POST", "/api/serveurs/retirer", `{"id":"atelier"}`, tok, true); w.Code != 200 {
		t.Fatalf("retrait : %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("fichier toujours présent après retrait")
	}
	if _, err := os.Stat(lay); !os.IsNotExist(err) {
		t.Fatal("disposition du serveur toujours présente après retrait")
	}
	if w := call(h, "GET", "/api/serveurs", "", tok, true); strings.Contains(w.Body.String(), "atelier") {
		t.Fatalf("serveur toujours listé : %s", w.Body.String())
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"Mon-Serveur": "mon-serveur", "Second serveur": "second-serveur", "Démo !": "demo", "@@": "serveur"} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, attendu %q", in, got, want)
		}
	}
}

// Comme Proxmox : la session expire après la durée d'inactivité, et au plus tard après la durée maximale.
func TestSessionExpiry(t *testing.T) {
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	s := NewSessions(2*time.Hour, 24*time.Hour)
	s.now = func() time.Time { return now }
	tok, _ := s.Open("admin")
	now = now.Add(90 * time.Minute)
	if _, ok := s.Get(tok); !ok {
		t.Fatal("session perdue avant 2 h d'inactivité")
	}
	now = now.Add(2*time.Hour + time.Minute)
	if _, ok := s.Get(tok); ok {
		t.Fatal("session encore valable après 2 h d'inactivité")
	}
	tok, _ = s.Open("admin")
	for i := 0; i < 24; i++ { // page ouverte : activité toutes les heures
		now = now.Add(time.Hour - time.Second)
		if _, ok := s.Get(tok); !ok {
			t.Fatalf("session perdue malgré l'activité (heure %d)", i)
		}
	}
	now = now.Add(time.Minute)
	if _, ok := s.Get(tok); ok {
		t.Fatal("session encore valable après 24 h")
	}
}

// Sans connexion (serveur limité à ce PC) : l'API répond sans session, mais seulement pour une adresse locale.
func TestNoLogin(t *testing.T) {
	s, h := newTestServer(t)
	s.NoLogin = true
	req := func(host string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/serveurs", nil)
		r.Host = host
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, host := range []string{"127.0.0.1:8443", "localhost:8443", "[::1]:8443"} {
		if w := req(host); w.Code != 200 {
			t.Errorf("%s : %d", host, w.Code)
		}
	}
	if w := req("piege.example:8443"); w.Code != http.StatusForbidden {
		t.Errorf("nom extérieur accepté sans connexion : %d", w.Code)
	}
	for addr, want := range map[string]bool{"127.0.0.1:8443": true, "localhost:8443": true, "[::1]:9443": true, "0.0.0.0:8443": false, ":8443": false, "192.0.2.10:8443": false} {
		if IsLoopbackListen(addr) != want {
			t.Errorf("IsLoopbackListen(%q) != %v", addr, want)
		}
	}
}

// Étape 2d : audit avec le jeton d'audit, « ! » si critique, sauvegarde limitée aux VM signalées.
func TestAudit(t *testing.T) {
	fake := fauxpve.New("vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000")
	fake.AcceptAudit("vmfactory-audit@pve!audit", "11111111-1111-1111-1111-111111111111")
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	dir := t.TempDir()
	_ = EnsureDataDir(dir)
	cfg := pve.Config{Name: "Démo", URL: ts.URL, Node: "pve", Pool: "vmfactory", ISOStorage: "local", VMStorage: "local-lvm",
		TokenID: "vmfactory@pve!demo", TokenSecret: "00000000-0000-0000-0000-000000000000",
		Fingerprint: pve.Fingerprint(ts.Certificate().Raw), WANBridge: "vmbr0", VMIDMin: 8000, VMIDMax: 8999}
	cfg.SetDefaults()
	if err := pve.WriteConfig(filepath.Join(dir, "serveurs", "demo.toml"), cfg); err != nil {
		t.Fatal(err)
	}
	acc, _ := OpenAccounts(dir)
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Jobs: NewJobs(), Version: "test", DataDir: dir, NoLogin: true,
		Servers: []Proxmox{{ID: "demo", Client: pve.New(cfg)}}}
	h := s.Handler()
	req := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "127.0.0.1:8443"
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	// Jeton sans droit de lire tout le serveur : audit réduit aux cases lisibles (les cases refusées par Proxmox
	// disparaissent, le rapport est marqué « partiel »)
	fake.SetLevel("aucun")
	if w := req("GET", "/api/audit?srv=demo", ""); !strings.Contains(w.Body.String(), `"partiel":true`) ||
		!strings.Contains(w.Body.String(), `"id":"version"`) || strings.Contains(w.Body.String(), `"id":"pare-feu"`) ||
		strings.Contains(w.Body.String(), "Lecture impossible") {
		t.Fatalf("audit sans droit de lecture : %s", w.Body.String())
	}
	// Tableau de bord du même compte : l'état du nœud refusé (403) n'est pas une erreur, les jauges l'indiquent
	if w := req("GET", "/api/tableau?srv=demo", ""); !strings.Contains(w.Body.String(), `"noeud_refuse":true`) ||
		strings.Contains(w.Body.String(), "état du nœud") {
		t.Fatalf("tableau sans Sys.Audit : %s", w.Body.String())
	}

	// Niveau « audit » : le jeton du serveur suffit (plus de jeton à part depuis 2d.9)
	fake.SetLevel("audit")
	s.forgetRights("demo")
	if w := req("GET", "/api/droits?srv=demo", ""); !strings.Contains(w.Body.String(), `"niveau":"audit"`) {
		t.Fatalf("droits au niveau audit : %s", w.Body.String())
	}
	// Audit : 8 cases, niveaux attendus avec les valeurs du faux Proxmox
	w := req("GET", "/api/audit?srv=demo", "")
	var out struct {
		Report pve.Report `json:"rapport"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Report.Checks) != 8 {
		t.Fatalf("audit : %v %s", err, w.Body.String())
	}
	want := map[string]string{"version": "voir", "mises-a-jour": "critique", "certificat": "voir", "sauvegardes": "ok",
		"stockage": "voir", "comptes": "ok", "pare-feu": "voir", "sans-sauvegarde": "voir"}
	for _, ch := range out.Report.Checks {
		if want[ch.ID] != ch.Level {
			t.Errorf("%s : niveau %s (attendu %s) — %s %v", ch.ID, ch.Level, want[ch.ID], ch.Summary, ch.Details)
		}
	}
	if !out.Report.Critical {
		t.Error("« ! » absent alors qu'une case est critique")
	}
	if w := req("GET", "/api/tableau?srv=demo", ""); !strings.Contains(w.Body.String(), `"critique":true`) {
		t.Errorf("le tableau de bord ne signale pas l'audit critique : %s", w.Body.String())
	} else if !strings.Contains(w.Body.String(), `"critiques":["mises-a-jour"]`) {
		t.Errorf("le tableau de bord ne dit pas quelles cases sont critiques : %s", w.Body.String())
	}
	// Sauvegarder demande le niveau « vmfactory » (VM du pool) ou « toutes » (n'importe quelle VM)
	fake.SetLevel("toutes") // la VM 100 est hors du pool : niveau « toutes »
	s.forgetRights("demo")
	// Sauvegarde : refusée pour une VM non signalée, acceptée pour une VM signalée
	if w := req("POST", "/api/audit/sauvegarder", `{"srv":"demo","vmid":8000,"stockage":"local"}`); w.Code != 400 {
		t.Fatalf("sauvegarde d'une VM non signalée acceptée : %d", w.Code)
	}
	if w := req("POST", "/api/audit/sauvegarder", `{"srv":"demo","vmid":100,"stockage":"local-lvm"}`); w.Code != 400 {
		t.Fatalf("stockage sans sauvegardes accepté : %d", w.Code)
	}
	if w := req("POST", "/api/audit/sauvegarder", `{"srv":"demo","vmid":100,"stockage":"local"}`); w.Code != 200 {
		t.Fatalf("sauvegarde : %d %s", w.Code, w.Body.String())
	}
	for i := 0; i < 200; i++ {
		done := false
		for _, j := range s.Jobs.Snapshot("demo") {
			if j.Action == "sauvegarder" && j.State == "ok" {
				done = true
			}
		}
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fake.Backups(100) != 1 {
		t.Fatalf("sauvegarde non lancée sur le Proxmox (%d)", fake.Backups(100))
	}
}

// Le CD d'outils des modèles se fabrique à partir des fichiers du projet.
func TestModelToolsCD(t *testing.T) {
	s := &Server{ProjectDir: "../../.."}
	iso, err := s.ModelToolsCD()
	if err != nil {
		t.Fatal(err)
	}
	if len(iso) < 16*2048 || !strings.Contains(string(iso), "MODELTOOLS") {
		t.Fatalf("CD d'outils invalide (%d octets)", len(iso))
	}
}

// Mise à jour des VM (2d.4) : jeton à part, garde-fou, vérification, mise à jour avec instantané, VM éteinte.
func TestUpdates(t *testing.T) {
	const majID, majSecret = "vmfactory-maj@pve!maj", "22222222-2222-2222-2222-222222222222"
	fake := fauxpve.New("vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000")
	fake.AcceptMaj(majID, majSecret)
	fake.Lag, fake.AgentIP, fake.ExecTime = 0, 100*time.Millisecond, 300*time.Millisecond
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	dir := t.TempDir()
	_ = EnsureDataDir(dir)
	cfg := pve.Config{Name: "Démo", URL: ts.URL, Node: "pve", Pool: "vmfactory", ISOStorage: "local", VMStorage: "local-lvm",
		TokenID: "vmfactory@pve!demo", TokenSecret: "00000000-0000-0000-0000-000000000000",
		Fingerprint: pve.Fingerprint(ts.Certificate().Raw), WANBridge: "vmbr0", VMIDMin: 8000, VMIDMax: 8999}
	cfg.SetDefaults()
	if err := pve.WriteConfig(filepath.Join(dir, "serveurs", "demo.toml"), cfg); err != nil {
		t.Fatal(err)
	}
	acc, _ := OpenAccounts(dir)
	jobs := NewJobs()
	jobs.Poll, jobs.AgentWait = 20*time.Millisecond, 5*time.Second
	main := pve.New(cfg)
	main.Wait = 20 * time.Millisecond
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Jobs: jobs, Version: "test", DataDir: dir, NoLogin: true,
		Servers: []Proxmox{{ID: "demo", Client: main}}}
	h := s.Handler()
	req := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "127.0.0.1:8443"
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	wait := func(action string, vmid int) Job {
		for i := 0; i < 500; i++ {
			for _, j := range s.Jobs.Snapshot("demo") {
				if j.Action == action && j.VMID == vmid && j.State != "en_cours" {
					return j
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s %d : pas terminé", action, vmid)
		return Job{}
	}
	// Niveau « audit » : la mise à jour est indisponible
	fake.SetLevel("audit")
	if w := req("GET", "/api/maj?srv=demo", ""); !strings.Contains(w.Body.String(), `"configure":false`) {
		t.Fatalf("niveau audit : %s", w.Body.String())
	}
	if w := req("POST", "/api/maj/action", `{"srv":"demo","vmid":8000,"action":"verifier"}`); w.Code != 400 {
		t.Fatalf("action sans droit acceptée : %d", w.Code)
	}
	// Niveau « vmfactory » : le jeton du serveur suffit
	fake.SetLevel("vmfactory")
	s.forgetRights("demo")
	s.Servers[0].Client.Wait = 20 * time.Millisecond
	// Liste : seulement les VM du pool (ni la VM 100 hors pool, ni les modèles)
	w := req("GET", "/api/maj?srv=demo", "")
	var list struct {
		VMs []majVM `json:"vms"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list.VMs) != 2 || list.VMs[0].VMID != 8000 || list.VMs[1].VMID != 8001 {
		t.Fatalf("liste : %s", w.Body.String())
	}
	// Garde-fou : VM hors pool, action inconnue
	if w := req("POST", "/api/maj/action", `{"srv":"demo","vmid":100,"action":"verifier"}`); w.Code != 400 {
		t.Fatalf("VM hors pool acceptée : %d", w.Code)
	}
	if w := req("POST", "/api/maj/action", `{"srv":"demo","vmid":8000,"action":"rm -rf /"}`); w.Code != 400 {
		t.Fatalf("action inconnue acceptée : %d", w.Code)
	}
	// Vérification de la VM allumée : 3 paquets
	if w := req("POST", "/api/maj/action", `{"srv":"demo","vmid":8000,"action":"verifier"}`); w.Code != 200 {
		t.Fatalf("vérifier : %d %s", w.Code, w.Body.String())
	}
	if j := wait("verifier", 8000); j.State != "ok" || !strings.Contains(j.Message, "3 mise(s)") {
		t.Fatalf("vérifier : %+v", j)
	}
	// Mise à jour avec instantané : noyau mis à jour -> redémarrage nécessaire
	if w := req("POST", "/api/maj/action", `{"srv":"demo","vmid":8000,"action":"mettre-a-jour","instantane":true}`); w.Code != 200 {
		t.Fatalf("mettre à jour : %d %s", w.Code, w.Body.String())
	}
	if j := wait("mettre-a-jour", 8000); j.State != "ok" || !strings.Contains(j.Message, "redémarrage nécessaire") {
		t.Fatalf("mise à jour : %+v", j)
	}
	if sn := fake.Snapshots(8000); len(sn) != 1 || !strings.HasPrefix(sn[0], "vmf-avant-maj-") {
		t.Fatalf("instantané : %v", sn)
	}
	if i, _ := s.majs().get("demo", 8000); len(i.Packages) != 0 || !i.Reboot || !strings.Contains(i.Log, "3 mis à jour") {
		t.Fatalf("état après mise à jour : %+v", i)
	}
	// Plage réduite : la VM 8000 en sort, n'est plus que présentée (hors_plage) et VM Factory refuse d'y toucher
	if w := req("POST", "/api/serveurs/plage", `{"srv":"demo","min":8001,"max":8999}`); w.Code != 200 {
		t.Fatalf("plage : %d %s", w.Code, w.Body.String())
	}
	if w := req("GET", "/api/tableau?srv=demo", ""); !strings.Contains(w.Body.String(), `"hors_plage":[{"vmid":8000`) {
		t.Fatalf("VM hors plage : %s", w.Body.String())
	}
	// Adoption de la VM 8000 (hors plage) : elle revient dans « Mes VM », marquée « adoptée » ; puis rendue
	if w := req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":8000,"adopter":true}`); w.Code != 200 {
		t.Fatalf("adopter : %d %s", w.Code, w.Body.String())
	}
	if w := req("GET", "/api/tableau?srv=demo", ""); !strings.Contains(w.Body.String(), `"adoptee":true`) || strings.Contains(w.Body.String(), `"hors_plage":[{`) {
		t.Fatalf("VM adoptée : %s", w.Body.String())
	}
	if !s.Servers[0].Client.Config().InScope(8000) {
		t.Fatal("VM adoptée hors du périmètre")
	}
	if w := req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":100,"adopter":true}`); w.Code != 403 {
		t.Fatalf("VM hors pool adoptée : %d", w.Code)
	}
	if w := req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":8000,"adopter":false}`); w.Code != 200 || s.Servers[0].Client.Config().InScope(8000) {
		t.Fatalf("rendre : %d", w.Code)
	}
	if w := req("POST", "/api/serveurs/plage", `{"srv":"demo","min":9000,"max":8000}`); w.Code != 400 {
		t.Fatalf("plage à l'envers acceptée : %d", w.Code)
	}
	if w := req("POST", "/api/serveurs/plage", `{"srv":"demo","min":8000,"max":8999}`); w.Code != 200 {
		t.Fatalf("plage rétablie : %d", w.Code)
	}
	main = s.Servers[0].Client
	// À partir d'ici, l'agent invité « redémarre » pendant chaque mise à jour (il est lui-même mis à jour) : la mise
	// à jour, détachée de l'agent, continue et VM Factory relit son résultat (bug du 17/12 : apt interrompu)
	fake.AgentRestart = true
	// VM éteinte : refusée sans « allumer » ; avec, elle est démarrée, mise à jour, puis rééteinte
	if w := req("POST", "/api/maj/action", `{"srv":"demo","vmid":8001,"action":"mettre-a-jour"}`); w.Code != 400 {
		t.Fatalf("VM éteinte mise à jour sans l'allumer : %d", w.Code)
	}
	if w := req("POST", "/api/maj/action", `{"srv":"demo","vmid":8001,"action":"mettre-a-jour","allumer":true}`); w.Code != 200 {
		t.Fatalf("mise à jour d'une VM éteinte : %d %s", w.Code, w.Body.String())
	}
	if j := wait("mettre-a-jour", 8001); j.State != "ok" || !strings.Contains(j.Message, "rééteinte") {
		t.Fatalf("mise à jour d'une VM éteinte : %+v", j)
	}
	if v, _ := fake.Get(8001); v.Status != "stopped" {
		t.Fatalf("VM 8001 pas rééteinte : %s", v.Status)
	}
	// Vérification d'une VM éteinte : refusée sans « allumer » ; avec, allumée, vérifiée puis rééteinte
	if w := req("POST", "/api/maj/action", `{"srv":"demo","vmid":8001,"action":"verifier"}`); w.Code != 400 {
		t.Fatalf("VM éteinte vérifiée sans l'allumer : %d", w.Code)
	}
	// juste après le démarrage, l'agent ne répond pas encore : VM Factory attend qu'il réponde au « ping » avant
	// d'envoyer sa commande, une seule fois
	fake.PingTimeouts = 3
	if w := req("POST", "/api/maj/action", `{"srv":"demo","vmid":8001,"action":"verifier","allumer":true}`); w.Code != 200 {
		t.Fatalf("vérifier une VM éteinte : %d %s", w.Code, w.Body.String())
	}
	if j := wait("verifier", 8001); j.State != "ok" || !strings.Contains(j.Message, "rééteinte") {
		t.Fatalf("vérification d'une VM éteinte : %+v", j)
	}
	// Redescendu au niveau « audit », le jeton ne peut plus lancer de commande dans une VM (Proxmox refuse)
	fake.SetLevel("audit")
	if _, err := main.CheckUpdates(8000); err == nil || !strings.Contains(err.Error(), "VM.GuestAgent.Unrestricted") {
		t.Fatalf("le jeton au niveau audit a pu lancer une commande : %v", err)
	}
}

// Méthode A (2d.9) : connexion root, préparation au niveau choisi, changement de niveau, double authentification.
func TestAdminPrepare(t *testing.T) {
	fake := fauxpve.New("ancien@pve!x", "00000000-0000-0000-0000-000000000000")
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	dir := t.TempDir()
	_ = EnsureDataDir(dir)
	acc, _ := OpenAccounts(dir)
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Jobs: NewJobs(), Version: "test", DataDir: dir, NoLogin: true}
	h := s.Handler()
	req := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		if !strings.HasPrefix(body, "{") {
			r = httptest.NewRequest("GET", path, nil)
		}
		r.Host = "127.0.0.1:8443"
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	// 1. Empreinte seule (sans jeton)
	w := req("/api/serveurs/verifier", `{"url":"`+ts.URL+`"}`)
	var probe struct {
		FP string `json:"empreinte"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &probe)
	if w.Code != 200 || probe.FP == "" || strings.Contains(w.Body.String(), "decouverte") {
		t.Fatalf("empreinte seule : %d %s", w.Code, w.Body.String())
	}
	// 2. Connexion root : mauvais mot de passe refusé, bon accepté
	if w := req("/api/serveurs/connexion", `{"url":"`+ts.URL+`","empreinte":"`+probe.FP+`","motdepasse":"faux"}`); w.Code != 400 {
		t.Fatalf("mauvais mot de passe accepté : %d", w.Code)
	}
	w = req("/api/serveurs/connexion", `{"url":"`+ts.URL+`","empreinte":"`+probe.FP+`","motdepasse":"`+fauxpve.RootPassword+`"}`)
	var sess struct {
		Session string        `json:"session"`
		D       pve.Discovery `json:"decouverte"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &sess)
	if w.Code != 200 || sess.Session == "" || len(sess.D.Nodes) != 1 {
		t.Fatalf("connexion root : %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), fauxpve.RootPassword) {
		t.Fatal("le mot de passe root est renvoyé à la page")
	}
	// 3. Préparation au niveau « audit » : le serveur est ajouté avec un jeton qui ne peut que lire
	body := `{"session":"` + sess.Session + `","niveau":"audit","nom":"Atelier","noeud":"pve","pool":"vmfactory",` +
		`"stockage_vm":"local-lvm","stockage_iso":"local","pont":"vmbr0","vmid_min":8000,"vmid_max":8999}`
	if w := req("/api/serveurs/preparer", body); w.Code != 200 {
		t.Fatalf("préparation : %d %s", w.Code, w.Body.String())
	}
	if w := req("/api/serveurs/preparer", body); w.Code != 400 { // une session ne sert qu'une fois
		t.Fatalf("session réutilisée : %d", w.Code)
	}
	c, err := pve.LoadConfig(filepath.Join(dir, "serveurs", "atelier.toml"))
	if err != nil || c.TokenID != "vmfactory@pve!serveur" || c.TokenSecret == "" {
		t.Fatalf("fichier : %+v %v", c, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "serveurs", "atelier.toml")); strings.Contains(string(b), fauxpve.RootPassword) {
		t.Fatal("le mot de passe root est écrit dans le fichier")
	}
	rights := func() pve.Rights {
		var r pve.Rights
		w := req("/api/droits?srv=atelier&relire=1", "")
		_ = json.Unmarshal(w.Body.Bytes(), &r)
		return r
	}
	if r := rights(); r.Level != "audit" || r.VMs || r.Update || r.Root {
		t.Fatalf("droits au niveau audit : %+v", r)
	}
	// 4. Changement de niveau : root, puis retour à « vmfactory » (les droits plus hauts sont retirés)
	change := func(level, code string) *httptest.ResponseRecorder {
		return req("/api/serveurs/droits", `{"srv":"atelier","niveau":"`+level+`","motdepasse":"`+fauxpve.RootPassword+`","code":"`+code+`"}`)
	}
	if w := change("root", ""); w.Code != 200 {
		t.Fatalf("passage root : %d %s", w.Code, w.Body.String())
	}
	if r := rights(); r.Level != "root" || !r.AllVMs || !r.VMs {
		t.Fatalf("droits root : %+v", r)
	}
	// Changement de droits : l'ancien audit est remplacé par un nouveau
	first := req("/api/audit?srv=atelier", "")
	var a1 struct {
		Le string `json:"le"`
	}
	_ = json.Unmarshal(first.Body.Bytes(), &a1)
	s.cache().mu.Lock()
	old := s.cache().reports["atelier"]
	old.At = old.At.Add(-10 * time.Minute) // rapport « ancien »
	s.cache().reports["atelier"] = old
	s.cache().mu.Unlock()
	if w := change("vmfactory", ""); w.Code != 200 {
		t.Fatalf("retour vmfactory : %d %s", w.Code, w.Body.String())
	}
	if r := rights(); r.Level != "vmfactory" || r.AllVMs || r.Root || !r.Update || r.BackupAll {
		t.Fatalf("droits vmfactory : %+v", r)
	}
	var a2 struct {
		Rep pve.Report `json:"rapport"`
	}
	_ = json.Unmarshal(req("/api/audit?srv=atelier", "").Body.Bytes(), &a2)
	if len(a2.Rep.Checks) != 8 || time.Since(a2.Rep.At) > time.Minute {
		t.Fatalf("pas de nouvel audit après le changement de droits : %d cases, fait le %v", len(a2.Rep.Checks), a2.Rep.At)
	}
	// 5. Double authentification : sans code, la page demande le code (428) ; avec le bon code, accepté
	fake.TFA = true
	if w := change("toutes", ""); w.Code != http.StatusPreconditionRequired {
		t.Fatalf("sans code 2FA : %d %s", w.Code, w.Body.String())
	}
	if w := change("toutes", "000000"); w.Code != 400 {
		t.Fatalf("mauvais code 2FA : %d", w.Code)
	}
	if w := change("toutes", fauxpve.TFACode); w.Code != 200 {
		t.Fatalf("avec code 2FA : %d %s", w.Code, w.Body.String())
	}
	if r := rights(); r.Level != "toutes" || !r.BackupAll {
		t.Fatalf("droits toutes : %+v", r)
	}
	// Niveau inconnu refusé
	if w := change("tout", fauxpve.TFACode); w.Code == 200 {
		t.Fatal("niveau inconnu accepté")
	}
}

// Un audit fait pendant que Proxmox ne répond pas est marqué « injoignable » et refait au bout d'une minute.
func TestAuditUnreachable(t *testing.T) {
	cfg := pve.Config{Name: "Éteint", URL: "https://127.0.0.1:1", Node: "pve", Pool: "vmfactory", ISOStorage: "local",
		VMStorage: "local-lvm", TokenID: "vmfactory@pve!serveur", TokenSecret: "x", Fingerprint: "AA", WANBridge: "vmbr0",
		VMIDMin: 8000, VMIDMax: 8999}
	c := pve.New(cfg)
	rep := c.Audit(time.Now())
	if !rep.Unreachable {
		t.Fatalf("rapport d'un Proxmox injoignable non marqué : %+v", rep.Checks[0])
	}
	s := &Server{Jobs: NewJobs(), Servers: []Proxmox{{ID: "eteint", Client: c}}}
	ac := s.cache()
	ac.mu.Lock()
	ac.reports["eteint"] = rep
	ac.mu.Unlock()
	if s.auditDue("eteint", AuditEvery) {
		t.Fatal("refait tout de suite : il faut attendre une minute")
	}
	rep.At = time.Now().Add(-2 * time.Minute)
	ac.mu.Lock()
	ac.reports["eteint"] = rep
	ac.mu.Unlock()
	if !s.auditDue("eteint", AuditEvery) {
		t.Fatal("rapport injoignable de plus d'une minute gardé")
	}
	rep.Unreachable = false
	ac.mu.Lock()
	ac.reports["eteint"] = rep
	ac.mu.Unlock()
	if s.auditDue("eteint", AuditEvery) {
		t.Fatal("rapport normal de 2 minutes refait (il doit être gardé 30 min)")
	}
	// Droits illisibles : non gardés en cache, et signalés comme non vérifiés
	if r := s.rights(s.Servers[0], false); !r.Unverifiable {
		t.Fatalf("droits d'un Proxmox injoignable : %+v", r)
	}
	if _, ok := s.access().rights["eteint"]; ok {
		t.Fatal("droits non vérifiés gardés en cache")
	}
}

// Appliquer des droits retire les anciens jetons à part (audit, mise à jour) du fichier du serveur : le niveau
// choisi n'est plus contourné, et ces jetons peuvent être supprimés dans Proxmox.
func TestRightsDropLegacyTokens(t *testing.T) {
	fake := fauxpve.New("vmfactory@pve!serveur", "00000000-0000-0000-0000-000000000000")
	fake.AcceptAudit("vmfactory-audit@pve!audit", "11111111-1111-1111-1111-111111111111")
	fake.AcceptMaj("vmfactory-maj@pve!maj", "22222222-2222-2222-2222-222222222222")
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	dir := t.TempDir()
	_ = EnsureDataDir(dir)
	cfg := pve.Config{Name: "Ancien", URL: ts.URL, Node: "pve", Pool: "vmfactory", ISOStorage: "local", VMStorage: "local-lvm",
		TokenID: "vmfactory@pve!serveur", TokenSecret: "00000000-0000-0000-0000-000000000000",
		AuditTokenID: "vmfactory-audit@pve!audit", AuditTokenSecret: "11111111-1111-1111-1111-111111111111",
		MajTokenID: "vmfactory-maj@pve!maj", MajTokenSecret: "22222222-2222-2222-2222-222222222222",
		Fingerprint: pve.Fingerprint(ts.Certificate().Raw), WANBridge: "vmbr0", VMIDMin: 8000, VMIDMax: 8999}
	cfg.SetDefaults()
	file := filepath.Join(dir, "serveurs", "ancien.toml")
	if err := pve.WriteConfig(file, cfg); err != nil {
		t.Fatal(err)
	}
	acc, _ := OpenAccounts(dir)
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Jobs: NewJobs(), Version: "test", DataDir: dir, NoLogin: true,
		Servers: []Proxmox{{ID: "ancien", Client: pve.New(cfg)}}}
	if r := s.rights(s.Servers[0], true); !r.Update {
		t.Fatalf("avant : l'ancien jeton de mise à jour devrait compter : %+v", r)
	}
	r := httptest.NewRequest("POST", "/api/serveurs/droits", strings.NewReader(`{"srv":"ancien","niveau":"audit","motdepasse":"`+fauxpve.RootPassword+`"}`))
	r.Host = "127.0.0.1:8443"
	r.Header.Set("X-VMF", "1")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("droits : %d %s", w.Code, w.Body.String())
	}
	b, _ := os.ReadFile(file)
	if strings.Contains(string(b), "audit_token") || strings.Contains(string(b), "maj_token") || !strings.Contains(string(b), "vmfactory@pve!serveur") {
		t.Fatalf("anciens jetons encore dans le fichier :\n%s", b)
	}
	if got := s.rights(s.Servers[0], true); got.Update || got.Level != "audit" {
		t.Fatalf("après : niveau audit attendu, sans mise à jour : %+v", got)
	}
	if _, err := s.majClient(s.Servers[0]); err == nil {
		t.Fatal("mise à jour encore possible au niveau audit")
	}
}

// Disposition (2e) : enregistrée par compte, forme vérifiée, retour au défaut.
func TestLayout(t *testing.T) {
	dir := t.TempDir()
	_ = EnsureDataDir(dir)
	acc, _ := OpenAccounts(dir)
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Jobs: NewJobs(), Version: "test", DataDir: dir, NoLogin: true}
	s.Servers = []Proxmox{{ID: "srv-a"}, {ID: "srv-b"}}
	h := s.Handler()
	req := func(method, url, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Host = "127.0.0.1:8443"
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	get := func(srv string) string { return req("GET", "/api/disposition?srv="+srv, "").Body.String() }
	// Ancienne disposition commune (2e.1) : recopiée pour chaque serveur à la première lecture, puis supprimée
	legacy := `{"version":1,"zones":{"gauche":["maj"]},"masques":["taches"]}`
	_ = os.MkdirAll(filepath.Join(dir, "dispositions"), 0o700)
	_ = os.WriteFile(s.legacyLayoutFile(LocalAccount), []byte(legacy), 0o600)
	if !strings.Contains(get("srv-a"), `"gauche":["maj"]`) || !strings.Contains(get("srv-b"), `"masques":["taches"]`) {
		t.Fatalf("migration : %s / %s", get("srv-a"), get("srv-b"))
	}
	if _, err := os.Stat(s.legacyLayoutFile(LocalAccount)); !os.IsNotExist(err) {
		t.Fatal("ancienne disposition non supprimée")
	}
	if w := req("GET", "/api/disposition?srv=inconnu", ""); w.Code != 404 {
		t.Fatalf("serveur inconnu : %d", w.Code)
	}
	// Enregistrée pour un serveur : l'autre garde la sienne
	good := `{"srv":"srv-a","disposition":{"version":1,"egales":true,"zones":{"haut":["autres"],"gauche":["vms","creer"],"droite":["taches"],"bas":["maj","modeles"],"jauges":["mem","cpu","sto","nbvm"],"audit":["a-version"]},"masques":["taches","a-pare-feu"]}}`
	if w := req("POST", "/api/disposition", good); w.Code != 200 {
		t.Fatalf("enregistrement : %d %s", w.Code, w.Body.String())
	}
	if b := get("srv-a"); !strings.Contains(b, `"gauche":["vms","creer"]`) || !strings.Contains(b, `"haut":["autres"]`) || !strings.Contains(b, `"egales":true`) || !strings.Contains(b, `"masques":["taches","a-pare-feu"]`) {
		t.Fatalf("relecture : %s", b)
	}
	if b := get("srv-b"); !strings.Contains(b, `"gauche":["maj"]`) {
		t.Fatalf("l'autre serveur a changé : %s", b)
	}
	if st, err := os.Stat(s.layoutFile(LocalAccount, "srv-a")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("fichier : %v %v", st, err)
	}
	for _, bad := range []string{
		`{"srv":"srv-a","disposition":{"version":2,"zones":{}}}`,                                               // version inconnue
		`{"srv":"srv-a","disposition":{"version":1,"zones":{"ailleurs":["vms"]}}}`,                             // zone inconnue
		`{"srv":"srv-a","disposition":{"version":1,"zones":{"gauche":["../../etc"]}}}`,                         // identifiant invalide
		`{"srv":"srv-a","disposition":{"version":1,"zones":{},"masques":["<script>"]}}`,                        // masque invalide
		`{"srv":"srv-a","disposition":{"version":1,"zones":{"gauche":["` + strings.Repeat("a", 9000) + `"]}}}`, // trop long
	} {
		if w := req("POST", "/api/disposition", bad); w.Code != 400 {
			t.Errorf("disposition invalide acceptée (%d) : %.80s", w.Code, bad)
		}
	}
	if w := req("POST", "/api/disposition", `{"srv":"inconnu","disposition":null}`); w.Code != 404 {
		t.Fatalf("serveur inconnu : %d", w.Code)
	}
	// Fichiers séparés par compte et par serveur, sans caractère du nom dans le chemin
	if s.layoutFile("alex", "srv-a") == s.layoutFile(LocalAccount, "srv-a") || s.layoutFile(LocalAccount, "srv-b") == s.layoutFile(LocalAccount, "srv-a") ||
		strings.Contains(s.layoutFile("../x", "../y"), "..") {
		t.Fatal("fichiers de disposition mal séparés")
	}
	// « Utiliser pour tous les serveurs »
	if w := req("POST", "/api/disposition", strings.Replace(good, `"srv":"srv-a"`, `"srv":"srv-a","tous":true`, 1)); w.Code != 200 || !strings.Contains(w.Body.String(), `"serveurs":2`) {
		t.Fatalf("tous : %d %s", w.Code, w.Body.String())
	}
	if b := get("srv-b"); !strings.Contains(b, `"gauche":["vms","creer"]`) {
		t.Fatalf("tous, srv-b : %s", b)
	}
	// Retour au défaut pour un seul serveur
	if w := req("POST", "/api/disposition", `{"srv":"srv-a","disposition":null}`); w.Code != 200 {
		t.Fatalf("retour au défaut : %d", w.Code)
	}
	if b := get("srv-a"); !strings.Contains(b, `"disposition":null`) {
		t.Fatalf("après retour au défaut : %s", b)
	}
	if b := get("srv-b"); !strings.Contains(b, `"gauche":["vms","creer"]`) {
		t.Fatalf("défaut d'un serveur a touché l'autre : %s", b)
	}
}

// Étape 2f : sur le réseau, le premier compte demande le code de première connexion.
func TestSetupCode(t *testing.T) {
	dir := t.TempDir()
	_ = EnsureDataDir(dir)
	code, err := SetupCode(dir)
	if err != nil || len(code) != 14 || strings.ContainsAny(code, "01OIL") {
		t.Fatalf("code : %q %v", code, err)
	}
	if again, _ := SetupCode(dir); again != code {
		t.Fatalf("le code change à chaque démarrage : %q puis %q", code, again)
	}
	if st, err := os.Stat(filepath.Join(dir, SetupCodeFile)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("fichier du code : %v %v", st, err)
	}
	acc, _ := OpenAccounts(dir)
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Jobs: NewJobs(), Version: "test", DataDir: dir, SetupCode: code}
	h := s.Handler()
	req := func(method, url, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Host = "vmfactory.example:8443"
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := req("GET", "/api/etat", ""); !strings.Contains(w.Body.String(), `"codeRequis":true`) {
		t.Fatalf("état : %s", w.Body.String())
	}
	for _, bad := range []string{`{"nom":"pirate","motDePasse":"douze-caracteres"}`, `{"nom":"pirate","motDePasse":"douze-caracteres","code":"AAAA-BBBB-CCCC"}`} {
		if w := req("POST", "/api/premier-compte", bad); w.Code != http.StatusForbidden {
			t.Fatalf("premier compte sans le bon code accepté : %d %s", w.Code, bad)
		}
	}
	if !acc.Empty() {
		t.Fatal("compte créé sans le code")
	}
	// Le code peut être tapé en minuscules et avec des espaces
	typed := strings.ToLower(strings.ReplaceAll(code, "-", " "))
	if w := req("POST", "/api/premier-compte", `{"nom":"admin","motDePasse":"douze-caracteres","code":"`+typed+`"}`); w.Code != 200 {
		t.Fatalf("bon code refusé : %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, SetupCodeFile)); !os.IsNotExist(err) {
		t.Fatal("le fichier du code reste après la création du compte")
	}
	if w := req("GET", "/api/etat", ""); strings.Contains(w.Body.String(), `"codeRequis":true`) {
		t.Fatalf("code encore demandé : %s", w.Body.String())
	}
}

// Création sans envoi d'ISO (compte personnel) : réglages déposés par l'agent invité, puis redémarrage.
func TestCreateViaAgent(t *testing.T) {
	fake := fauxpve.New("vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000")
	fake.AgentIP, fake.AgentDone = 0, 0
	fake.SetLevel("perso")
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	cfg := pve.Config{Name: "Démo", URL: ts.URL, Node: "pve", Pool: "vmfactory", ISOStorage: "local", VMStorage: "local-lvm",
		TokenID: "vmfactory@pve!demo", TokenSecret: "00000000-0000-0000-0000-000000000000",
		Fingerprint: pve.Fingerprint(ts.Certificate().Raw), WANBridge: "vmbr0", VMIDMin: 8000, VMIDMax: 8999}
	c := pve.New(cfg)
	c.Wait = time.Millisecond
	perms, err := c.Permissions()
	if err != nil {
		t.Fatal(err)
	}
	if rt := pve.ComputeRights(perms, cfg.Pool, cfg.VMStorage, cfg.ISOStorage); rt.ISOUpload || !rt.AgentWrite || !rt.Create {
		t.Fatalf("droits du compte personnel : %+v", rt)
	}
	jobs := NewJobs()
	jobs.Poll, jobs.AgentWait = 5*time.Millisecond, 5*time.Second
	p := Proxmox{ID: "demo", Client: c}
	req := CreateRequest{Server: "demo", Template: 9001, Name: "test2", CPUs: 1, MemGB: 1, User: "alex", Domain: "maison.internal", Password: "exemple",
		viaAgent: true, agentScript: []byte("#!/bin/bash\n# agent d'essai\n")}
	job, err := jobs.Create(p, "admin", req)
	if err != nil {
		t.Fatal(err)
	}
	var res Job
	for i := 0; i < 500 && res.State == ""; i++ {
		for _, x := range jobs.Snapshot("demo") {
			if x.ID == job.ID && x.State != "en_cours" {
				res = x
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if res.State != "ok" || !strings.Contains(res.Message, "alex@") {
		t.Fatalf("création par l'agent : %+v", res)
	}
	if env, ok := fake.File(res.VMID, "/var/lib/lab-init/incoming.lab.env"); !ok || !strings.Contains(env, "LAB_DOMAIN='maison.internal'") {
		t.Fatalf("réglages non déposés : %q", env)
	}
	if a, ok := fake.File(res.VMID, "/usr/local/sbin/lab-init"); !ok || !strings.Contains(a, "agent d'essai") {
		t.Fatal("agent VM Factory non déposé")
	}
	if len(fake.ISOs()) != 0 || fake.CDROM(res.VMID) != "" {
		t.Fatalf("un CD a été utilisé : %v %q", fake.ISOs(), fake.CDROM(res.VMID))
	}
}

// TestPasswordChange : l'actuel est exigé, l'ancien ne marche plus, les autres sessions sont fermées, la sienne reste.
func TestPasswordChange(t *testing.T) {
	s, h := newTestServer(t)
	mine := sessionOf(t, call(h, "POST", "/api/premier-compte", `{"nom":"alex","motDePasse":"exemple-ancien-1"}`, "", true))
	other := sessionOf(t, call(h, "POST", "/api/connexion", `{"nom":"alex","motDePasse":"exemple-ancien-1"}`, "", true))
	if w := call(h, "POST", "/api/mot-de-passe", `{"actuel":"exemple-ancien-1","nouveau":"exemple-nouveau-2"}`, "", true); w.Code != http.StatusUnauthorized {
		t.Fatalf("accepté sans session : %d", w.Code)
	}
	for body, want := range map[string]string{
		`{"actuel":"faux","nouveau":"exemple-nouveau-2"}`:            "actuel incorrect",
		`{"actuel":"exemple-ancien-1","nouveau":"court"}`:            "trop court",
		`{"actuel":"exemple-ancien-1","nouveau":"exemple-ancien-1"}`: "identique",
	} {
		if w := call(h, "POST", "/api/mot-de-passe", body, mine, true); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s : %d %s", body, w.Code, w.Body.String())
		}
	}
	if w := call(h, "POST", "/api/mot-de-passe", `{"actuel":"exemple-ancien-1","nouveau":"exemple-nouveau-2"}`, mine, true); w.Code != 200 {
		t.Fatalf("changement refusé : %d %s", w.Code, w.Body.String())
	}
	if w := call(h, "GET", "/api/serveurs", "", mine, true); w.Code != 200 {
		t.Fatalf("sa propre session fermée : %d", w.Code)
	}
	if w := call(h, "GET", "/api/serveurs", "", other, true); w.Code != http.StatusUnauthorized {
		t.Fatalf("autre session encore ouverte : %d", w.Code)
	}
	if w := call(h, "POST", "/api/connexion", `{"nom":"alex","motDePasse":"exemple-ancien-1"}`, "", true); w.Code != http.StatusUnauthorized {
		t.Fatalf("ancien mot de passe accepté : %d", w.Code)
	}
	again, err := OpenAccounts(filepath.Dir(s.Accounts.path)) // enregistré : vrai aussi après un redémarrage
	if err != nil || again.Check("alex", "exemple-nouveau-2", "192.0.2.1") != nil {
		t.Fatalf("nouveau mot de passe non enregistré : %v", err)
	}
}

// TestOutPoolVMs : VM hors du pool de VM Factory : présentées à part, adoptables seulement au niveau « toutes », jamais
// supprimables ; conteneurs ignorés ; adoption oubliée si la VM disparaît (numéro réutilisable par une autre VM).
func TestOutPoolVMs(t *testing.T) {
	const id, secret = "vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000"
	fake := fauxpve.New(id, secret)
	fake.Lag, fake.AgentIP = 0, 0
	fake.AddGuest(fauxpve.VM{VMID: 8050, Name: "dans-la-plage", Pool: "autre", Status: "running"}) // numéro dans la plage, autre pool
	fake.AddGuest(fauxpve.VM{VMID: 106, Name: "conteneur", Status: "running", Type: "lxc"})
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	dir := t.TempDir()
	if err := EnsureDataDir(dir); err != nil {
		t.Fatal(err)
	}
	cfg := pve.Config{Name: "Démo", URL: ts.URL, Node: "pve", Pool: "vmfactory", ISOStorage: "local", VMStorage: "local-lvm",
		TokenID: id, TokenSecret: secret, Fingerprint: pve.Fingerprint(ts.Certificate().Raw), WANBridge: "vmbr0", VMIDMin: 8000, VMIDMax: 8999}
	file := filepath.Join(dir, "serveurs", "demo.toml")
	if err := pve.WriteConfig(file, cfg); err != nil {
		t.Fatal(err)
	}
	servers, _ := LoadServers(dir)
	acc, _ := OpenAccounts(dir)
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, time.Hour), Jobs: NewJobs(), Version: "test", DataDir: dir, NoLogin: true, Servers: servers}
	h := s.Handler()
	req := func(m, p, b string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(m, p, strings.NewReader(b))
		r.Host = "127.0.0.1:8443"
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	type board struct {
		VMs    []vmRow `json:"vms"`
		Others []vmRow `json:"autres"`
	}
	look := func() (b board) {
		t.Helper()
		if err := json.Unmarshal(req("GET", "/api/tableau?srv=demo", "").Body.Bytes(), &b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	if b := look(); len(b.VMs) != 2 || len(b.Others) != 2 || b.Others[0].VMID != 100 || b.Others[1].Pool != "autre" {
		t.Fatalf("présentation : %+v", b)
	}
	for _, x := range []string{"100", "8050"} { // non adoptée : intouchable, même si son numéro est dans la plage
		if w := req("POST", "/api/vm/action", `{"srv":"demo","vmid":`+x+`,"action":"arreter"}`); w.Code != 400 {
			t.Fatalf("VM %s arrêtée sans adoption : %d", x, w.Code)
		}
		if w := req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":`+x+`,"adopter":true}`); w.Code != 403 {
			t.Fatalf("VM %s adoptée sans le niveau « toutes » : %d", x, w.Code)
		}
	}
	fake.SetLevel("toutes")
	s.rights(s.list()[0], true)
	for _, x := range []string{"100", "8050"} {
		if w := req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":`+x+`,"adopter":true}`); w.Code != 200 {
			t.Fatalf("adopter %s : %d %s", x, w.Code, w.Body.String())
		}
	}
	if w := req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":106,"adopter":true}`); w.Code != 400 {
		t.Fatalf("conteneur adopté : %d", w.Code)
	}
	if b := look(); len(b.VMs) != 4 || len(b.Others) != 0 || b.VMs[0].OutPool || b.VMs[1].OutPool || !b.VMs[2].OutPool || !b.VMs[2].Adopted {
		t.Fatalf("après adoption : %+v", b)
	}
	if w := req("POST", "/api/vm/action", `{"srv":"demo","vmid":100,"action":"supprimer"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "bloquée") {
		t.Fatalf("suppression hors pool : %d %s", w.Code, w.Body.String())
	}
	if err := s.list()[0].Client.Destroy(100); err != pve.ErrOutPool {
		t.Fatalf("Destroy hors pool : %v", err)
	}
	if err := s.list()[0].Client.Stop(100); err != nil {
		t.Fatalf("arrêt d'une VM adoptée : %v", err)
	}
	// VM adoptée sans agent invité : signalée, vérification refusée tout de suite avec un message clair, puis option
	// activée et VM redémarrée ; paquet absent de la VM : échec expliqué
	fake.AddGuest(fauxpve.VM{VMID: 109, Name: "sans-agent", Status: "running", NoAgent: true})
	fake.AddGuest(fauxpve.VM{VMID: 110, Name: "sans-paquet", Status: "running", NoAgent: true, Mute: true})
	s.Jobs.Poll, agentInstallWait = 5*time.Millisecond, 200*time.Millisecond
	defer func() { agentInstallWait = 4 * time.Minute }()
	if w := req("GET", "/api/vm/agent?srv=demo&vmid=109", ""); w.Code != 400 {
		t.Fatalf("agent d'une VM non adoptée : %d", w.Code)
	}
	for _, x := range []struct{ id, want string }{{"109", "ok"}, {"110", "echec"}} {
		req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":`+x.id+`,"adopter":true}`)
		seen := ""
		for _, v := range look().VMs {
			if v.VMID == atoi(x.id) {
				seen = v.Agent
			}
		}
		if seen != pve.AgentOption {
			t.Fatalf("agent absent de la VM %s non signalé : %q", x.id, seen)
		}
		if w := req("POST", "/api/maj/action", `{"srv":"demo","vmid":`+x.id+`,"action":"verifier"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "Agent QEMU") {
			t.Fatalf("vérification sans agent : %d %s", w.Code, w.Body.String())
		}
		if w := req("POST", "/api/vm/agent", `{"srv":"demo","vmid":`+x.id+`}`); w.Code != 200 {
			t.Fatalf("activation : %d %s", w.Code, w.Body.String())
		}
		var j Job
		for i := 0; i < 400 && (j.State == "" || j.State == "en_cours"); i++ {
			time.Sleep(5 * time.Millisecond)
			j = s.Jobs.Snapshot("demo")[0]
		}
		if j.State != x.want || x.want == "echec" && !strings.Contains(j.Message, "qemu-guest-agent est installé") {
			t.Fatalf("VM %s : %+v", x.id, j)
		}
		var st pve.AgentState
		_ = json.Unmarshal(req("GET", "/api/vm/agent?srv=demo&vmid="+x.id, "").Body.Bytes(), &st)
		if !st.Option || st.Pending || st.Replies != (x.want == "ok") {
			t.Fatalf("état de l'agent de %s : %+v", x.id, st)
		}
		req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":`+x.id+`,"adopter":false}`)
		fake.Remove(atoi(x.id))
	}

	// Bureau qui ouvre un menu au lieu de s'éteindre : une seule demande suffit, par le noyau (Debian) ou forcée après
	// écriture des données (AlmaLinux) ; agent présent : arrêt habituel, aucune touche envoyée
	for _, x := range []struct {
		vm   fauxpve.VM
		want string
	}{{fauxpve.VM{NoAgent: true, Menu: true, SysRq: 438}, "suo"}, {fauxpve.VM{Mute: true, Menu: true, SysRq: 438}, "suo"},
		{fauxpve.VM{NoAgent: true, Menu: true, SysRq: 16}, "suo stop"}, {fauxpve.VM{Menu: true}, ""}, {fauxpve.VM{NoAgent: true}, ""}} {
		x.vm.VMID, x.vm.Name, x.vm.Status = 111, "bureau", "running"
		fake.AddGuest(x.vm)
		req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":111,"adopter":true}`)
		c := s.list()[0].Client
		c.Wait = 5 * time.Millisecond
		if err := c.Stop(111); err != nil {
			t.Fatalf("arrêt %+v : %v", x.vm, err)
		}
		if st, keys := fake.State(111); st != "stopped" || keys != x.want {
			t.Fatalf("arrêt %+v : %s %q", x.vm, st, keys)
		}
		req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":111,"adopter":false}`)
		fake.Remove(111)
	}

	// Suppression activée pour UNE VM adoptée : elle seule devient supprimable ; refusée pour une VM non adoptée ou du pool
	allow := func(id, on string) int {
		return req("POST", "/api/serveurs/suppression", `{"srv":"demo","vmid":`+id+`,"activer":`+on+`}`).Code
	}
	if allow("8000", "true") != 400 || allow("9001", "true") != 400 || allow("100", "true") != 200 {
		t.Fatal("activation de la suppression")
	}
	if b := look(); !b.VMs[2].DeleteOK || b.VMs[3].DeleteOK {
		t.Fatalf("suppression activée : %+v", b.VMs)
	}
	if allow("100", "false") != 200 || s.list()[0].Client.Destroy(100) != pve.ErrOutPool {
		t.Fatal("suppression non bloquée de nouveau")
	}
	allow("100", "true")
	allow("8050", "true")
	req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":8050,"adopter":false}`) // rendue puis reprise : de nouveau bloquée
	req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":8050,"adopter":true}`)
	if s.list()[0].Client.Destroy(8050) != pve.ErrOutPool {
		t.Fatal("VM rendue puis reprise : suppression restée active")
	}
	if err := s.list()[0].Client.Destroy(100); err != nil {
		t.Fatalf("suppression activée : %v", err)
	}
	look()
	if c, _ := pve.LoadConfig(file); c.HasAdopted(100) || !c.HasAdopted(8050) {
		t.Fatalf("adoptions gardées : %v", c.Adopted)
	}
	if w := req("POST", "/api/serveurs/adopter", `{"srv":"demo","vmid":8050,"adopter":false}`); w.Code != 200 || len(look().Others) != 1 {
		t.Fatalf("rendre : %d", w.Code)
	}
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }
