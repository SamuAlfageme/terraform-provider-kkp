package kkpmock

import (
	"net/http"
	"sort"
	"strings"
)

// newBindings is what KKP's owner-binding-creator sets up in a new user cluster: one labelled binding per
// cluster role it manages, which the API then adds subjects to.
func newBindings() map[string]map[string]map[string]any {
	return map[string]map[string]map[string]any{"cluster-admin": {}, "edit": {}, "view": {}}
}

// newNamespaces are the namespaces of a new user cluster.
func newNamespaces() map[string]bool {
	return map[string]bool{"default": true, "kube-system": true, "kube-public": true, "kube-node-lease": true}
}

// namespaceRoles are the roles KKP's user cluster controller creates in every namespace.
var namespaceRoles = []string{"namespace-admin", "namespace-editor", "namespace-viewer"}

func saKey(namespace, name string) string { return "ServiceAccount:" + namespace + "/" + name }

// subjectOf turns a ClusterRoleUser/RoleUser body into the RBAC subject KKP stores, keyed for lookups.
func (s *Server) subjectOf(b body) (string, map[string]any, *apiErr) {
	email, group, sa, ns := str(b, "userEmail"), str(b, "group"), str(b, "serviceAccount"), str(b, "serviceAccountNamespace")
	switch {
	case email != "":
		return "User:" + strings.ToLower(email), map[string]any{"kind": "User", "apiGroup": "rbac.authorization.k8s.io", "name": email}, nil
	case group != "":
		if b["oidcGroup"] == true && s.OIDCGroupsPrefix != "" && !strings.HasPrefix(group, s.OIDCGroupsPrefix) {
			group = s.OIDCGroupsPrefix + group
		}
		return "Group:" + group, map[string]any{"kind": "Group", "apiGroup": "rbac.authorization.k8s.io", "name": group}, nil
	case sa != "":
		return saKey(ns, sa), map[string]any{"kind": "ServiceAccount", "name": sa, "namespace": ns}, nil
	}
	return "", nil, fail(http.StatusBadRequest, "either user email or group or service account must be set")
}

// subjectList returns a binding's subjects in a stable order, or nil (KKP answers an empty binding with null).
func subjectList(subjects map[string]map[string]any) []any {
	keys := make([]string, 0, len(subjects))
	for k := range subjects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []any
	for _, k := range keys {
		out = append(out, subjects[k])
	}
	return out
}

// ClusterRoleSubjects returns the subject keys ("User:<email>", "Group:<name>", "ServiceAccount:<ns>/<name>") bound
// to a cluster role, or for a role in a namespace when namespace is set; sorted.
func (s *Server) ClusterRoleSubjects(projectID, clusterID, namespace, role string) []string {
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
	subjects := c.bindings[role]
	if namespace != "" {
		subjects = c.roleBindings[namespace+"/"+role]
	}
	var out []string
	for k := range subjects {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func registerRBACRoutes() {
	clusterOf := func(s *Server, a args, sa string) (*cluster, *apiErr) {
		p, e := s.project(a[0], sa)
		if e != nil {
			return nil, e
		}
		return s.cluster(p, a[1])
	}

	// Cluster role bindings: subjects are added to and removed from the binding KKP created for the role.
	clusterBinding := func(s *Server, a args, b body, sa string) (map[string]map[string]any, string, map[string]any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return nil, "", nil, e
		}
		key, subject, e := s.subjectOf(b)
		if e != nil {
			return nil, "", nil, e
		}
		subjects, ok := c.bindings[a[2]]
		if !ok {
			return nil, "", nil, fail(http.StatusInternalServerError, "the cluster role binding not found")
		}
		return subjects, key, subject, nil
	}
	handle("GET", cid+`/clusterbindings`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		roles := make([]string, 0, len(c.bindings))
		for role := range c.bindings {
			roles = append(roles, role)
		}
		sort.Strings(roles)
		var out []any
		for _, role := range roles {
			out = append(out, map[string]any{"roleRefName": role, "subjects": subjectList(c.bindings[role])})
		}
		return 200, out, nil
	})
	handle("POST", cid+`/clusterroles/([^/]+)/clusterbindings`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		subjects, key, subject, e := clusterBinding(s, a, b, sa)
		if e != nil {
			return 0, nil, e
		}
		if _, ok := subjects[key]; ok {
			return 0, nil, fail(http.StatusBadRequest, "%s already connected to the cluster role %s", key, a[2])
		}
		subjects[key] = subject
		return 200, map[string]any{"roleRefName": a[2], "subjects": subjectList(subjects)}, nil
	})
	handle("DELETE", cid+`/clusterroles/([^/]+)/clusterbindings`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		subjects, key, _, e := clusterBinding(s, a, b, sa)
		if e != nil {
			return 0, nil, e
		}
		delete(subjects, key)
		return 200, map[string]any{"roleRefName": a[2], "subjects": subjectList(subjects)}, nil
	})

	// Namespaced role bindings: the role must exist in the namespace; KKP creates its binding on the first subject.
	role := func(s *Server, a args, b body, sa string) (*cluster, string, map[string]any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return nil, "", nil, e
		}
		key, subject, e := s.subjectOf(b)
		if e != nil {
			return nil, "", nil, e
		}
		if !c.namespaces[a[2]] || !contains(namespaceRoles, a[3]) {
			return nil, "", nil, fail(http.StatusNotFound, "roles.rbac.authorization.k8s.io %q not found", a[3])
		}
		return c, key, subject, nil
	}
	handle("GET", cid+`/bindings`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		keys := make([]string, 0, len(c.roleBindings))
		for k := range c.roleBindings {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []any
		for _, k := range keys {
			ns, role, _ := strings.Cut(k, "/")
			out = append(out, map[string]any{"namespace": ns, "roleRefName": role, "subjects": subjectList(c.roleBindings[k])})
		}
		return 200, out, nil
	})
	handle("POST", cid+`/roles/([^/]+)/([^/]+)/bindings`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, key, subject, e := role(s, a, b, sa)
		if e != nil {
			return 0, nil, e
		}
		subjects, ok := c.roleBindings[a[2]+"/"+a[3]]
		if !ok {
			subjects = map[string]map[string]any{}
			c.roleBindings[a[2]+"/"+a[3]] = subjects
		}
		if _, ok := subjects[key]; ok {
			return 0, nil, fail(http.StatusBadRequest, "%s already connected to role %s", key, a[3])
		}
		subjects[key] = subject
		return 200, map[string]any{"namespace": a[2], "roleRefName": a[3], "subjects": subjectList(subjects)}, nil
	})
	handle("DELETE", cid+`/roles/([^/]+)/([^/]+)/bindings`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, key, _, e := role(s, a, b, sa)
		if e != nil {
			return 0, nil, e
		}
		subjects, ok := c.roleBindings[a[2]+"/"+a[3]]
		if !ok {
			return 0, nil, fail(http.StatusBadRequest, "the role binding not found in namespace %s", a[2])
		}
		delete(subjects, key)
		return 200, map[string]any{"namespace": a[2], "roleRefName": a[3], "subjects": subjectList(subjects)}, nil
	})
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// RemoveBindingSubject removes a subject (a key as ClusterRoleSubjects returns it) from a binding outside of the API,
// as a cluster admin with kubectl would.
func (s *Server) RemoveBindingSubject(projectID, clusterID, namespace, role, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.projects[projectID].clusters[clusterID]
	if namespace == "" {
		delete(c.bindings[role], key)
		return
	}
	delete(c.roleBindings[namespace+"/"+role], key)
}
