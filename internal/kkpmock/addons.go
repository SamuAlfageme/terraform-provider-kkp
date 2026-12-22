package kkpmock

import (
	"encoding/json"
	"net/http"
	"time"
)

// child is an object in a user cluster that is deleted asynchronously.
type child struct {
	Obj      map[string]any
	deleting int
}

// AccessibleAddons are the addons that users who are not admins may install (KKP's accessible addons setting).
var AccessibleAddons = []string{"cluster-autoscaler", "kube-state-metrics", "metallb", "multus", "node-exporter"}

// Applications is the application catalog (ApplicationDefinitions): name → versions.
var Applications = map[string][]string{
	"cert-manager":  {"v1.16.1", "v1.17.2"},
	"ingress-nginx": {"4.11.3", "4.12.1"},
}

// lookup finds a child, counting down a deletion in progress like the other asynchronous deletions.
func lookup(m map[string]*child, key string) (*child, bool) {
	ch, ok := m[key]
	if ok && ch.deleting > 0 {
		ch.deleting--
		if ch.deleting == 0 {
			delete(m, key)
			ok = false
		}
	}
	return ch, ok
}

func (s *Server) startDelete(ch *child) {
	if ch.deleting == 0 {
		ch.Obj["deletionTimestamp"] = now()
		ch.deleting = s.DeletePolls + 1
	}
}

// longDuration answers a duration the way metav1.Duration marshals it ("10m" → "10m0s").
func longDuration(v any) any {
	s, ok := v.(string)
	if !ok || s == "" {
		return v
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return v
	}
	return d.String()
}

func registerAddonRoutes() {
	clusterOf := func(s *Server, a args, sa string) (*cluster, *apiErr) {
		p, e := s.project(a[0], sa)
		if e != nil {
			return nil, e
		}
		return s.cluster(p, a[1])
	}

	// Addons
	addonOf := func(s *Server, a args, sa string) (*child, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return nil, e
		}
		ch, ok := lookup(c.addons, a[2])
		if !ok {
			return nil, fail(http.StatusNotFound, "addons.kubermatic.k8c.io %q not found", a[2])
		}
		return ch, nil
	}
	addonSpec := func(b body) map[string]any {
		spec := obj(b, "spec")
		out := map[string]any{"continuouslyReconcile": spec["continuouslyReconcile"] == true}
		if vars := obj(spec, "variables"); len(vars) > 0 {
			out["variables"] = vars
		}
		return out
	}
	handle("GET", cid+`/addons`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		return 200, list(c.addons, func(ch *child) any { return ch.Obj }), nil
	})
	handle("POST", cid+`/addons`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		name := str(b, "name")
		if name == "" {
			return 0, nil, fail(http.StatusBadRequest, "addon name must be set")
		}
		if sa != "" && !contains(AccessibleAddons, name) {
			return 0, nil, fail(http.StatusUnauthorized, "addon not accessible: %s", name)
		}
		if _, ok := lookup(c.addons, name); ok {
			return 0, nil, fail(http.StatusConflict, "addons.kubermatic.k8c.io %q already exists", name)
		}
		o := map[string]any{"id": name, "name": name, "creationTimestamp": now(), "spec": addonSpec(b)}
		c.addons[name] = &child{Obj: o}
		return 201, o, nil
	})
	handle("GET", cid+`/addons/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		ch, e := addonOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		return 200, ch.Obj, nil
	})
	handle("PATCH", cid+`/addons/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		ch, e := addonOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		// KKP replaces the variables and the reconcile flag; it does not merge them.
		spec := addonSpec(b)
		spec["isDefault"] = obj(ch.Obj, "spec")["isDefault"]
		ch.Obj["spec"] = spec
		return 200, ch.Obj, nil
	})
	handle("DELETE", cid+`/addons/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		ch, e := addonOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		s.startDelete(ch)
		return 200, nil, nil
	})

	// Application installations
	appOf := func(s *Server, a args, sa string) (*cluster, *child, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return nil, nil, e
		}
		ch, ok := lookup(c.apps, a[2]+"/"+a[3])
		if !ok {
			return nil, nil, fail(http.StatusNotFound, "applicationinstallations.apps.kubermatic.k8c.io %q not found", a[3])
		}
		return c, ch, nil
	}
	// appSpec validates a spec as KKP's webhook does and stores it as the API answers it.
	appSpec := func(b body) (map[string]any, *apiErr) {
		spec := clone(obj(b, "spec"))
		app, version := str(spec, "applicationRef", "name"), str(spec, "applicationRef", "version")
		versions, ok := Applications[app]
		if !ok {
			return nil, fail(http.StatusBadRequest, `admission webhook "applicationinstallations.apps.kubermatic.k8c.io" denied the request: `+
				`spec.applicationRef.name: Not found: %q`, app)
		}
		if !contains(versions, version) {
			return nil, fail(http.StatusBadRequest, `admission webhook "applicationinstallations.apps.kubermatic.k8c.io" denied the request: `+
				`spec.applicationRef.version: Not found: %q`, version)
		}
		if str(spec, "namespace", "name") == "" {
			return nil, fail(http.StatusBadRequest, `admission webhook "applicationinstallations.apps.kubermatic.k8c.io" denied the request: `+
				`spec.namespace.name: Required value`)
		}
		// The API takes "values" but stores and returns valuesBlock only.
		if v, ok := spec["values"]; ok {
			if spec["valuesBlock"] == nil || spec["valuesBlock"] == "" {
				// KKP converts it to YAML; JSON is YAML too.
				raw, _ := json.Marshal(v)
				spec["valuesBlock"] = string(raw)
			}
			delete(spec, "values")
		}
		spec["reconciliationInterval"] = longDuration(spec["reconciliationInterval"])
		if spec["reconciliationInterval"] == nil {
			spec["reconciliationInterval"] = "0s"
		}
		if helm := obj(spec, "deployOptions", "helm"); helm != nil {
			if helm["atomic"] == true && (helm["wait"] != true || str(helm, "timeout") == "" || str(helm, "timeout") == "0s") {
				return nil, fail(http.StatusBadRequest, `admission webhook "applicationinstallations.apps.kubermatic.k8c.io" denied the request: `+
					`spec.deployOptions.helm: Forbidden: if atomic=true then wait must also be true and timeout must be set`)
			}
			helm["timeout"] = longDuration(helm["timeout"])
		}
		return spec, nil
	}
	ready := map[string]any{"method": "helm", "conditions": []any{
		map[string]any{"type": "ManifestsRetrieved", "status": "True", "reason": "TemplateSucceeded"},
		map[string]any{"type": "Ready", "status": "True", "reason": "InstallationSuccessful"},
	}}
	handle("GET", cid+`/applicationinstallations`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		return 200, list(c.apps, func(ch *child) any { return ch.Obj }), nil
	})
	handle("POST", cid+`/applicationinstallations`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, e := clusterOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		name, ns := str(b, "name"), str(b, "namespace")
		if name == "" || ns == "" {
			return 0, nil, fail(http.StatusBadRequest, "name and namespace must be set")
		}
		if _, ok := lookup(c.apps, ns+"/"+name); ok {
			return 0, nil, fail(http.StatusConflict, "applicationinstallations.apps.kubermatic.k8c.io %q already exists", name)
		}
		spec, e := appSpec(b)
		if e != nil {
			return 0, nil, e
		}
		c.namespaces[ns] = true
		if obj(spec, "namespace")["create"] == true {
			c.namespaces[str(spec, "namespace", "name")] = true
		}
		o := map[string]any{"name": name, "namespace": ns, "creationTimestamp": now(), "spec": spec, "status": ready}
		for _, k := range []string{"labels", "annotations"} {
			if m := obj(b, k); len(m) > 0 {
				o[k] = m
			}
		}
		c.apps[ns+"/"+name] = &child{Obj: o}
		return 201, o, nil
	})
	handle("GET", cid+`/applicationinstallations/([^/]+)/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		_, ch, e := appOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		return 200, ch.Obj, nil
	})
	handle("PUT", cid+`/applicationinstallations/([^/]+)/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		c, ch, e := appOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		// Only the spec is taken from the body.
		spec, e := appSpec(b)
		if e != nil {
			return 0, nil, e
		}
		if obj(spec, "namespace")["create"] == true {
			c.namespaces[str(spec, "namespace", "name")] = true
		}
		ch.Obj["spec"] = spec
		return 200, ch.Obj, nil
	})
	handle("DELETE", cid+`/applicationinstallations/([^/]+)/([^/]+)`, func(s *Server, r *http.Request, a args, b body, sa string) (int, any, *apiErr) {
		_, ch, e := appOf(s, a, sa)
		if e != nil {
			return 0, nil, e
		}
		s.startDelete(ch)
		return 200, nil, nil
	})
}
