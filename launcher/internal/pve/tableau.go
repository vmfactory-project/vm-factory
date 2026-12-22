package pve

// Lectures pour le tableau de bord du serveur VM Factory (étape 2a) : état du nœud, stockage, tâches.
// Toutes en lecture seule. Droits nécessaires : Sys.Audit sur /nodes (rôle PVEAuditor), Datastore.Audit
// sur le stockage des VM.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// NodeStatus : charge et mémoire du nœud.
type NodeStatus struct {
	CPU      float64 `json:"cpu"`      // charge processeur, de 0 à 1
	CPUs     int     `json:"cpus"`     // nombre de processeurs logiques
	MemUsed  int64   `json:"memUsed"`  // octets
	MemTotal int64   `json:"memTotal"` // octets
	Load1    string  `json:"load1"`    // charge moyenne sur 1 min
	Uptime   int64   `json:"uptime"`   // secondes
	Version  string  `json:"version"`  // ex. « 9.2.24 »
}

// NodeStatus lit /nodes/{node}/status.
func (c *Client) NodeStatus() (NodeStatus, error) {
	data, err := c.call(http.MethodGet, "/nodes/"+url.PathEscape(c.cfg.Node)+"/status", nil)
	if err != nil {
		return NodeStatus{}, err
	}
	var raw struct {
		CPU     float64 `json:"cpu"`
		CPUInfo struct {
			CPUs int `json:"cpus"`
		} `json:"cpuinfo"`
		Memory struct {
			Total int64 `json:"total"`
			Used  int64 `json:"used"`
		} `json:"memory"`
		LoadAvg    []string `json:"loadavg"`
		Uptime     int64    `json:"uptime"`
		PVEVersion string   `json:"pveversion"` // « pve-manager/9.2.24/abcdef… »
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return NodeStatus{}, err
	}
	st := NodeStatus{CPU: raw.CPU, CPUs: raw.CPUInfo.CPUs, MemUsed: raw.Memory.Used, MemTotal: raw.Memory.Total, Uptime: raw.Uptime}
	if len(raw.LoadAvg) > 0 {
		st.Load1 = raw.LoadAvg[0]
	}
	if parts := strings.Split(raw.PVEVersion, "/"); len(parts) >= 2 {
		st.Version = parts[1]
	}
	return st, nil
}

// StorageStatus : occupation d'un stockage.
type StorageStatus struct {
	Name  string `json:"name"`
	Type  string `json:"type"`  // lvmthin, zfspool, dir…
	Used  int64  `json:"used"`  // octets
	Total int64  `json:"total"` // octets
}

// StorageStatus lit l'occupation du stockage des VM (clé vm_storage de la configuration).
func (c *Client) StorageStatus() (StorageStatus, error) {
	path := "/nodes/" + url.PathEscape(c.cfg.Node) + "/storage/" + url.PathEscape(c.cfg.VMStorage) + "/status"
	data, err := c.call(http.MethodGet, path, nil)
	if err != nil {
		return StorageStatus{}, err
	}
	var raw struct {
		Type  string `json:"type"`
		Used  int64  `json:"used"`
		Total int64  `json:"total"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return StorageStatus{}, err
	}
	return StorageStatus{Name: c.cfg.VMStorage, Type: raw.Type, Used: raw.Used, Total: raw.Total}, nil
}

// Task : une tâche récente du nœud (clonage, démarrage…).
type Task struct {
	Type   string `json:"type"`   // qmclone, qmstart, imgcopy…
	ID     string `json:"id"`     // souvent le numéro de la VM
	User   string `json:"user"`   // qui l'a lancée
	Status string `json:"status"` // « OK », un message d'erreur, ou vide si en cours
	Start  int64  `json:"start"`  // date de début (secondes depuis 1970)
}

// Tasks : les dernières tâches visibles par le jeton, la plus récente d'abord.
func (c *Client) Tasks(limit int) ([]Task, error) {
	data, err := c.call(http.MethodGet, "/nodes/"+url.PathEscape(c.cfg.Node)+"/tasks",
		url.Values{"limit": {strconv.Itoa(limit)}})
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		User      string `json:"user"`
		Status    string `json:"status"`
		StartTime int64  `json:"starttime"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(raw))
	for _, t := range raw {
		out = append(out, Task{Type: t.Type, ID: t.ID, User: t.User, Status: t.Status, Start: t.StartTime})
	}
	return out, nil
}

// shown : VM suivie par le tableau de bord (pool de VM Factory, ou adoptée).
func (c *Client) shown(g Guest) bool {
	return g.Template != 1 && g.Type != "lxc" && (g.Pool == c.cfg.Pool || c.cfg.HasAdopted(g.VMID))
}

// PoolIPs : adresses IPv4 des VM allumées du pool, demandées en parallèle à l'agent invité.
// Une VM dont l'agent ne répond pas est absente du résultat ; la seconde liste dit pourquoi (AgentWhy).
func (c *Client) PoolIPs(guests []Guest, wait time.Duration) (map[int][]string, map[int]string) {
	out, why := map[int][]string{}, map[int]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, g := range guests {
		if !c.shown(g) || g.Status != "running" {
			continue
		}
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ips, err := c.AgentIPv4(id)
			mu.Lock()
			defer mu.Unlock()
			if err == nil && len(ips) > 0 {
				out[id] = ips
			} else if w := AgentWhy(err); w != "" {
				why[id] = w
			}
		}(g.VMID)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select { // on n'attend pas indéfiniment une VM lente : le tableau de bord doit s'afficher
	case <-done:
	case <-time.After(wait):
	}
	mu.Lock()
	defer mu.Unlock()
	copyOut, copyWhy := make(map[int][]string, len(out)), make(map[int]string, len(why))
	for k, v := range out {
		copyOut[k] = v
	}
	for k, v := range why {
		copyWhy[k] = v
	}
	return copyOut, copyWhy
}

// LiveStatus remplace l'état des VM du pool par leur état EN DIRECT. La liste générale de Proxmox
// (/cluster/resources) n'est mise à jour que toutes les 10 secondes environ : sans cette lecture, une VM
// arrêtée resterait affichée « allumée » pendant quelques secondes (constaté sur Proxmox VE 9.3).
func (c *Client) LiveStatus(guests []Guest, wait time.Duration) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	live := map[int]string{}
	for _, g := range guests {
		if !c.shown(g) {
			continue
		}
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			data, err := c.call(http.MethodGet, c.qemu(id)+"/status/current", nil)
			var st struct {
				Status string `json:"status"`
			}
			if err == nil && json.Unmarshal(data, &st) == nil && st.Status != "" {
				mu.Lock()
				live[id] = st.Status
				mu.Unlock()
			}
		}(g.VMID)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(wait):
	}
	mu.Lock()
	defer mu.Unlock()
	for i := range guests {
		if s, ok := live[guests[i].VMID]; ok {
			guests[i].Status = s
		}
	}
}
