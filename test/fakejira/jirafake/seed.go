package jirafake

import "time"

type status struct{ id, name, key, category string }

var statuses = map[string]status{
	"To Do":       {"10000", "To Do", "new", "To Do"},
	"In Progress": {"3", "In Progress", "indeterminate", "In Progress"},
	"In Review":   {"10001", "In Review", "indeterminate", "In Progress"},
	"Done":        {"10002", "Done", "done", "Done"},
}

var priorities = []string{"Lowest", "Low", "Medium", "High", "Highest"}
var issueKinds = []struct{ id, name string }{{"10000", "Epic"}, {"10001", "Task"}, {"10002", "Bug"}, {"10003", "Story"}, {"10004", "Sub-task"}}
var components = []string{"Clusters", "Networking", "Secrets", "Databases", "Delivery"}
var resolutions = []string{"Done", "Won't Do", "Duplicate", "Cannot Reproduce"}
var severities = []string{"Sev 1", "Sev 2", "Sev 3"}

func (s *Server) seed() {
	s.users = []*user{
		{name: "alice", display: "Alice Nguyen", account: "5b10a2844c20165700ede21g", email: "alice@example.test"},
		{name: "bob", display: "Bob Okafor", account: "5b10ac8d82e05b22cc7d4ef5", email: "bob@example.test"},
		{name: "carol", display: "Carol Reyes", account: "5b109f2e9729b51b54dc274d", email: "carol@example.test"},
		{name: "svc-muster", display: "Muster service account", account: "5b10a0effa615349cb016cd8", email: "svc@example.test"},
	}
	s.tokens = map[string]string{"alice-pat": "alice", "bob-pat": "bob", "service-pat": "svc-muster"}
	s.projects = []*project{
		{key: "PLAT", name: "Platform engineering", members: map[string]bool{"alice": true, "bob": true, "carol": true, "svc-muster": true}},
		{key: "SEC", name: "Security findings", members: map[string]bool{"alice": true, "carol": true}},
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	add := func(prj, kind, summary, status, priority, assignee, epic string, hours int, desc string, labels ...string) *issue {
		i := s.newIssue(prj)
		i.kind, i.summary, i.status, i.priority, i.assignee, i.reporter, i.epic, i.description, i.labels = kind, summary, status, priority, assignee, "carol", epic, desc, labels
		i.created = now.Add(-time.Duration(hours+200) * time.Hour)
		i.updated = now.Add(-time.Duration(hours) * time.Hour)
		if status == "Done" {
			i.resolution = "Done"
		}
		return i
	}
	up := add("PLAT", "Epic", "Kubernetes 1.34 upgrade across all clusters", "In Progress", "High", "alice", "", 30,
		"Move the management and workload clusters from 1.32 to 1.34. One minor version at a time, staging first.", "upgrade")
	up.epicName = "K8s 1.34"
	harden := add("PLAT", "Epic", "Network and secrets hardening", "In Progress", "High", "bob", "", 52, "STIG follow-ups for the network layer and secret handling.", "stig")
	harden.epicName = "Hardening"
	a := add("PLAT", "Task", "Upgrade staging control plane to 1.33", "Done", "High", "alice", up.key, 96, "Drain one control plane node at a time and check etcd health between nodes.", "upgrade", "staging")
	b := add("PLAT", "Task", "Upgrade staging control plane to 1.34", "In Progress", "High", "alice", up.key, 3, "Blocked until the deprecated flowcontrol API is gone from our manifests.", "upgrade", "staging")
	c := add("PLAT", "Story", "Replace deprecated flowcontrol.apiserver.k8s.io/v1beta3 manifests", "In Review", "Medium", "bob", up.key, 5, "Found by kubectl-convert across the GitOps repo.", "upgrade")
	add("PLAT", "Task", "Rebuild RHEL 9 node image with containerd 2.x", "To Do", "Medium", "", up.key, 40, "image-builder pipeline, then roll workers.", "upgrade", "images")
	d := add("PLAT", "Story", "Default-deny Cilium network policy for tenant namespaces", "In Progress", "High", "bob", harden.key, 8,
		"Start in audit mode, read Hubble drops for a week, then enforce.", "cilium", "stig")
	add("PLAT", "Bug", "Hubble relay restarts after Cilium 1.17 upgrade", "To Do", "Medium", "", harden.key, 27, "Restarts every few hours with a TLS handshake error.", "cilium")
	e := add("PLAT", "Task", "Rotate the Vault root CA before it expires", "To Do", "Highest", "alice", harden.key, 12, "The intermediate expires in 60 days. Plan the overlap window.", "vault", "pki")
	add("PLAT", "Bug", "Vault agent injector fails after pod restart", "In Progress", "High", "bob", harden.key, 6, "Injector webhook times out when the leader changes.", "vault")
	f := add("PLAT", "Task", "Move Muster and GitLab databases to CloudNativePG", "In Progress", "Medium", "carol", "", 20, "CNPG with barman backups to the on-prem object store.", "cnpg", "database")
	g := add("PLAT", "Bug", "CNPG replica lag alert fires during nightly backup", "To Do", "Low", "", "", 70, "Lag peaks at 90 s while the base backup runs.", "cnpg", "alerting")
	add("PLAT", "Task", "Write the Flux bootstrap runbook for air-gapped sites", "Done", "Low", "bob", "", 140, "Include how to seed the OCI registry.", "docs", "airgap")
	h := add("PLAT", "Story", "Keycloak group sync for cluster RBAC", "To Do", "Medium", "alice", "", 60, "Map Keycloak groups to ClusterRoleBindings through the OIDC groups claim.", "keycloak")
	v := add("SEC", "Bug", "Critical CVE in ingress controller image", "In Progress", "Highest", "alice", "", 2, "Trivy reports a remote code execution. Patch and rebuild from the Iron Bank base.", "cve")
	add("SEC", "Task", "Quarterly access review for cluster-admin", "To Do", "Medium", "carol", "", 90, "List every subject bound to cluster-admin and confirm each one.", "audit")
	sub := add("PLAT", "Sub-task", "Check etcd snapshot restore on staging", "To Do", "Medium", "alice", "", 4, "Restore into a scratch node.", "upgrade")
	sub.parent = b.key
	a.addComment(s, "alice", "All three nodes done. etcd stayed healthy.", now.Add(-97*time.Hour))
	b.addComment(s, "carol", "Waiting on the manifest changes before we start.", now.Add(-30*time.Hour))
	d.addComment(s, "bob", "Audit mode is on. The only drops so far are from the metrics scraper.", now.Add(-9*time.Hour))
	e.addComment(s, "alice", "Draft plan is in the team page.", now.Add(-13*time.Hour))
	due := now.Add(10 * 24 * time.Hour).Format(time.DateOnly)
	b.due, e.due = due, due
	b.fixVersions = []string{"2026.2"}
	s.links = []link{{from: c.key, to: b.key, out: "blocks", in: "is blocked by"}, {from: g.key, to: f.key, out: "relates to", in: "relates to"}, {from: h.key, to: v.key, out: "relates to", in: "relates to"}}
}
