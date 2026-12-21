package kkpmock

import (
	"net/http"
	"time"
)

// veleroLabel is put on clusters by KKP's Velero controller, which needs it to uninstall Velero again.
const veleroLabel = "k8c.io/cluster-backup-installed"

func backupLocation(c *cluster) string {
	return str(c.Obj, "spec", "backupConfig", "backupStorageLocation", "name")
}

// reconcileBackup is KKP's Velero controller: it installs Velero when backups are enabled and removes it,
// schedules included, when they are disabled. Without its label it does not know that there is anything to remove.
func reconcileBackup(c *cluster) {
	labels := obj(c.Obj, "labels")
	installed := labels[veleroLabel] != nil
	switch enabled := backupLocation(c) != ""; {
	case enabled && !installed:
		if labels == nil {
			labels = map[string]any{}
			c.Obj["labels"] = labels
		}
		labels[veleroLabel] = "yes"
		c.veleroPolls = 2
	case !enabled && installed:
		delete(labels, veleroLabel)
		c.schedules = map[string]map[string]any{}
	}
}

// EtcdBackupConfigs returns the specs of a cluster's etcd backup configs.
func (s *Server) EtcdBackupConfigs(projectID, clusterID string) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	if p := s.projects[projectID]; p != nil && p.clusters[clusterID] != nil {
		for _, b := range p.clusters[clusterID].etcdBackups {
			out = append(out, clone(obj(b, "spec")))
		}
	}
	return out
}

// BackupStorageLocation returns the spec and the credentials of a backup storage location, or nil.
func (s *Server) BackupStorageLocation(projectID, name string) (spec, creds map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[projectID]
	if p == nil || p.cbsls[name] == nil {
		return nil, nil
	}
	return clone(obj(p.cbsls[name], "spec")), clone(p.cbslCreds[name])
}

// SetBackupStorageLocationField sets a spec field the provider does not manage, as a dashboard user could.
func (s *Server) SetBackupStorageLocationField(projectID, name, field string, v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	obj(s.projects[projectID].cbsls[name], "spec")[field] = v
}

func registerBackupRoutes() {
	clusterOf := func(s *Server, a args, sa string) (*cluster, *apiErr) {
		p, e := s.project(a[0], sa)
		if e != nil {
			return nil, e
		}
		return s.cluster(p, a[1])
	}

	// Etcd backup configs
	ebcOf := func(s *Server, a args, sa string) (map[string]any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return nil, e
		}
		b, ok := c.etcdBackups[a[2]]
		if !ok {
			return nil, fail(http.StatusNotFound, "etcdbackupconfigs.kubermatic.k8c.io %q not found", a[2])
		}
		return b, nil
	}
	ebcSpec := func(clusterID string, in map[string]any) map[string]any {
		out := map[string]any{"clusterId": clusterID}
		for _, k := range []string{"schedule", "keep", "destination"} {
			if in[k] != nil {
				out[k] = in[k]
			}
		}
		return out
	}
	handle("POST", cid+`/etcdbackupconfigs`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		id := a[1] + "-" + randID(10)
		c.etcdBackups[id] = map[string]any{"id": id, "name": str(b, "name"), "creationTimestamp": now(), "spec": ebcSpec(a[1], obj(b, "spec")), "status": map[string]any{}}
		return 201, c.etcdBackups[id], nil
	})
	handle("GET", cid+`/etcdbackupconfigs/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		ebc, e := ebcOf(s, a, sa)
		return 200, ebc, e
	})
	handle("PATCH", cid+`/etcdbackupconfigs/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		ebc, e := ebcOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		ebc["spec"] = ebcSpec(a[1], b)
		return 200, ebc, nil
	})
	// The config stays visible with a deletionTimestamp while KKP deletes its backups.
	handle("DELETE", cid+`/etcdbackupconfigs/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		ebc, e := ebcOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		ebc["deletionTimestamp"] = now()
		return 200, nil, nil
	})

	// Cluster backup storage locations
	const cbsl = `/api/v2/projects/([^/]+)/clusterbackupstoragelocation`
	cbslOf := func(s *Server, a args, sa string) (*project, map[string]any, *apiErr) {
		p, e := s.project(a[0], sa)
		if e != nil {
			return nil, nil, e
		}
		l, ok := p.cbsls[a[1]]
		if !ok {
			return nil, nil, fail(http.StatusNotFound, "ClusterBackupStorageLocation %q not found", a[1])
		}
		return p, l, nil
	}
	cbslSpec := func(name string, in map[string]any) map[string]any {
		spec := clone(in)
		spec["credential"] = map[string]any{"name": "credential-" + name, "key": "cloud-credentials"}
		return spec
	}
	handle("POST", cbsl, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		p, e := s.project(a[0], sa)
		if e != nil {
			return 0, nil, e
		}
		name := str(b, "name") + "-" + a[0]
		if p.cbsls[name] != nil {
			return 0, nil, fail(http.StatusConflict, "clusterbackupstoragelocations.kubermatic.k8c.io %q already exists", name)
		}
		spec := cbslSpec(name, obj(b, "cbslSpec"))
		config := obj(spec, "config")
		if config == nil {
			// KKP writes the default into a nil map and panics.
			return 0, nil, fail(http.StatusInternalServerError, "assignment to entry in nil map")
		}
		if config["checksumAlgorithm"] == nil {
			config["checksumAlgorithm"] = "CRC32"
		}
		p.cbsls[name] = map[string]any{"name": name, "displayName": str(b, "name"), "spec": spec, "status": map[string]any{}}
		p.cbslCreds[name] = obj(b, "credentials")
		return 201, p.cbsls[name], nil
	})
	handle("GET", cbsl+`/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		_, l, e := cbslOf(s, a, sa)
		return 200, l, e
	})
	handle("PATCH", cbsl+`/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		p, l, e := cbslOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		l["spec"] = cbslSpec(a[1], obj(b, "cbslSpec"))
		// Incomplete credentials leave the stored ones alone.
		if c := obj(b, "credentials"); str(c, "accessKeyId") != "" && str(c, "secretAccessKey") != "" {
			p.cbslCreds[a[1]] = c
		}
		return 200, l, nil
	})
	handle("DELETE", cbsl+`/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		p, e := s.project(a[0], sa)
		if e != nil {
			return 0, nil, e
		}
		delete(p.cbsls, a[1])
		delete(p.cbslCreds, a[1])
		return 200, nil, nil
	})

	// Cluster backup schedules, stored as Velero Schedule objects in the user cluster
	veleroOf := func(s *Server, a args, sa string) (*cluster, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return nil, e
		}
		if backupLocation(c) == "" || c.veleroPolls > 0 {
			c.veleroPolls--
			if c.veleroPolls == 0 {
				return nil, fail(http.StatusNotFound, `namespaces "velero" not found`)
			}
			return nil, fail(http.StatusInternalServerError, `no matches for kind "Schedule" in version "velero.io/v1"`)
		}
		return c, nil
	}
	handle("POST", cid+`/clusterbackupschedule`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := veleroOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		name := str(b, "name")
		if c.schedules[name] != nil {
			return 0, nil, fail(http.StatusConflict, "schedules.velero.io %q already exists", name)
		}
		spec := clone(obj(b, "spec"))
		tpl := obj(spec, "template")
		if tpl == nil {
			return 0, nil, fail(http.StatusBadRequest, "spec.template is required")
		}
		tpl["metadata"] = map[string]any{"labels": map[string]any{"system/project": a[0], "system/cluster": a[1], "system/backup-origin": "kkp-controllers"}}
		// Durations come back in Go's format, and as 0s when unset.
		ttl, err := time.ParseDuration("0" + str(tpl, "ttl"))
		if str(tpl, "ttl") != "" && err != nil {
			return 0, nil, fail(http.StatusBadRequest, "invalid ttl: %v", err)
		}
		tpl["ttl"] = ttl.String()
		c.schedules[name] = map[string]any{"kind": "Schedule", "apiVersion": "velero.io/v1",
			"metadata": map[string]any{"name": name, "namespace": "velero", "creationTimestamp": now()}, "spec": spec, "status": map[string]any{}}
		return 201, map[string]any{"name": name, "spec": spec}, nil
	})
	handle("GET", cid+`/clusterbackupschedule/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := veleroOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		if c.schedules[a[2]] == nil {
			return 0, nil, fail(http.StatusNotFound, "schedules.velero.io %q not found", a[2])
		}
		return 200, c.schedules[a[2]], nil
	})
	handle("DELETE", cid+`/clusterbackupschedule/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := veleroOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		delete(c.schedules, a[2])
		return 200, nil, nil
	})
}

// DisableBackups turns backups off on every cluster of the project, as a dashboard user could.
func (s *Server) DisableBackups(projectID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.projects[projectID].clusters {
		delete(obj(c.Obj, "spec"), "backupConfig")
		reconcileBackup(c)
	}
}
