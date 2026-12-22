package kkpmock

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
)

type clusterSA struct {
	Obj map[string]any
	// tokenPolls is how many kubeconfig requests still find the token secret empty.
	tokenPolls int
}

// ClusterServiceAccountRoles returns the cluster roles a cluster service account is bound to, sorted.
func (s *Server) ClusterServiceAccountRoles(projectID, clusterID, namespace, name string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.projects[projectID]
	if !ok {
		return nil
	}
	c, ok := p.clusters[clusterID]
	if !ok {
		return nil
	}
	var roles []string
	for role, subjects := range c.bindings {
		if _, ok := subjects[saKey(namespace, name)]; ok {
			roles = append(roles, role)
		}
	}
	sort.Strings(roles)
	return roles
}

func registerClusterSARoutes() {
	cid := `/api/v2/projects/([^/]+)/clusters/([^/]+)`
	clusterOf := func(s *Server, a args, sa string) (*cluster, *apiErr) {
		p, e := s.project(a[0], sa)
		if e != nil {
			return nil, e
		}
		return s.cluster(p, a[1])
	}
	saOf := func(s *Server, a args, sa string) (*cluster, *clusterSA, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return nil, nil, e
		}
		csa, ok := c.sas[a[2]+"/"+a[3]]
		if !ok {
			return nil, nil, fail(http.StatusNotFound, "serviceaccounts %q not found", a[3])
		}
		return c, csa, nil
	}

	handle("GET", cid+`/serviceaccount`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		return 200, list(c.sas, func(x *clusterSA) any { return x.Obj }), nil
	})
	handle("POST", cid+`/serviceaccount`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		name, ns := str(b, "name"), str(b, "namespace")
		if name == "" {
			return 0, nil, fail(http.StatusBadRequest, "name must be set")
		}
		if ns == "" {
			return 0, nil, fail(http.StatusBadRequest, "namespace must be set")
		}
		if _, ok := c.sas[ns+"/"+name]; ok {
			return 0, nil, fail(http.StatusConflict, "serviceaccounts %q already exists", name)
		}
		obj := map[string]any{"id": name, "name": name, "namespace": ns, "creationTimestamp": now()}
		c.sas[ns+"/"+name] = &clusterSA{Obj: obj, tokenPolls: 1}
		return 201, obj, nil
	})
	handle("DELETE", cid+`/serviceaccount/([^/]+)/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, _, e := saOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		// KKP removes the account from every binding before deleting it.
		for _, subjects := range c.bindings {
			delete(subjects, saKey(a[2], a[3]))
		}
		for _, subjects := range c.roleBindings {
			delete(subjects, saKey(a[2], a[3]))
		}
		delete(c.sas, a[2]+"/"+a[3])
		return 200, nil, nil
	})
	handle("GET", cid+`/serviceaccount/([^/]+)/([^/]+)/kubeconfig`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, csa, e := saOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		if csa.tokenPolls > 0 {
			csa.tokenPolls--
			return 0, nil, fail(http.StatusInternalServerError, "no token defined in the service account's secret")
		}
		id := str(c.Obj, "id")
		return 200, rawBody(fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- cluster:
    certificate-authority-data: bW9jaw==
    server: %s
  name: %s
contexts:
- context:
    cluster: %s
    user: sa-%s
  name: %s
current-context: %s
users:
- name: sa-%s
  user:
    token: mock-sa-token.%s.%s
`, str(c.Obj, "status", "url"), id, id, a[3], id, id, a[3], a[2], a[3])), nil
	})
	handle("GET", cid+`/serviceaccount/([^/]+)/([^/]+)/permissions`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, _, e := saOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		var out []any
		for role, subjects := range c.bindings {
			if _, ok := subjects[saKey(a[2], a[3])]; ok {
				out = append(out, map[string]any{"scope": "Cluster", "roleRefName": role, "namespace": ""})
			}
		}
		for key, subjects := range c.roleBindings {
			if _, ok := subjects[saKey(a[2], a[3])]; ok {
				ns, role, _ := strings.Cut(key, "/")
				out = append(out, map[string]any{"scope": "Namespace", "roleRefName": role, "namespace": ns})
			}
		}
		return 200, out, nil
	})
}
