package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
)

// proof is one request that shows whether a token has a scope, and that can change nothing:
// it reads, or its body says nothing, or it names what can't exist. DigitalOcean answers 403
// to a token without the scope before it looks at the rest.
//
// EACH THAT IS NO GET STANDS IN THE DEFINITION TO THE LETTER, under program.reads. So the
// engine sends no other request of the kind.
type proof struct {
	scope, method, path, body string

	// can is what the scope lets a token do.
	can string
}

// nobodys is an id that no resource has.
const nobodys = "00000000-0000-4000-8000-000000000000"

// readProofs are of what every level may read. spaces:read is behind no address.
var readProofs = []proof{
	{scope: "actions:read", path: "/v2/actions?per_page=1"},
	{scope: "regions:read", path: "/v2/regions?per_page=1"},
	{scope: "sizes:read", path: "/v2/sizes?per_page=1"},
	{scope: "image:read", path: "/v2/images?per_page=1"},
	{scope: "snapshot:read", path: "/v2/snapshots?per_page=1"},
	{scope: "droplet:read", path: "/v2/droplets?per_page=1"},
	{scope: "block_storage:read", path: "/v2/volumes?per_page=1"},
	{scope: "block_storage_action:read", path: "/v2/volumes/" + nobodys + "/actions"},
	{scope: "block_storage_snapshot:read", path: "/v2/volumes/" + nobodys + "/snapshots"},
	{scope: "firewall:read", path: "/v2/firewalls?per_page=1"},
	{scope: "load_balancer:read", path: "/v2/load_balancers?per_page=1"},
	{scope: "vpc:read", path: "/v2/vpcs?per_page=1"},
	{scope: "vpc_peering:read", path: "/v2/vpc_peerings?per_page=1"},
	{scope: "nat_gateway:read", path: "/v2/vpc_nat_gateways?per_page=1"},
	{scope: "reserved_ip:read", path: "/v2/reserved_ips?per_page=1"},
	{scope: "domain:read", path: "/v2/domains?per_page=1"},
	{scope: "certificate:read", path: "/v2/certificates?per_page=1"},
	{scope: "cdn:read", path: "/v2/cdn/endpoints?per_page=1"},
	{scope: "database:read", path: "/v2/databases"},
	{scope: "kubernetes:read", path: "/v2/kubernetes/clusters?per_page=1"},
	{scope: "app:read", path: "/v2/apps?per_page=1"},
	{scope: "monitoring:read", path: "/v2/monitoring/alerts?per_page=1"},
	{scope: "uptime:read", path: "/v2/uptime/checks?per_page=1"},
	{scope: "project:read", path: "/v2/projects?per_page=1"},
	{scope: "tag:read", path: "/v2/tags?per_page=1"},
	{scope: "ssh_key:read", path: "/v2/account/keys?per_page=1"},
}

// writeProofs are of what Operate has and Read has not: one for each sort of resource.
var writeProofs = []proof{
	{"droplet:create", http.MethodPost, "/v2/droplets", "{}", "create Droplets"},
	{"droplet:update", http.MethodPost, "/v2/droplets/0/actions", "{", "power, resize and rebuild Droplets"},
	{"droplet:delete", http.MethodDelete, "/v2/droplets/0", "", "delete Droplets"},
	{"block_storage:delete", http.MethodDelete, "/v2/volumes/" + nobodys, "", "delete volumes"},
	{"firewall:update", http.MethodPut, "/v2/firewalls/" + nobodys, "{}", "change firewalls"},
	{"load_balancer:delete", http.MethodDelete, "/v2/load_balancers/" + nobodys, "", "delete load balancers"},
	{"vpc:update", http.MethodPatch, "/v2/vpcs/" + nobodys, "{}", "change VPCs"},
	{"domain:update", http.MethodPut, "/v2/domains/crewlet-check.invalid/records/0", "{}", "change DNS records"},
	{"database:update", http.MethodPut, "/v2/databases/" + nobodys + "/resize", "{}", "resize and change databases"},
	{"kubernetes:update", http.MethodPut, "/v2/kubernetes/clusters/" + nobodys, "{}", "change Kubernetes clusters"},
	{"app:update", http.MethodPut, "/v2/apps/" + nobodys, "{}", "change apps"},
	{"tag:create", http.MethodPost, "/v2/tags", "{}", "create tags"},
}

// administerProofs are of what Administer adds. droplet:admin is behind no address.
var administerProofs = []proof{
	{scope: "kubernetes:access_cluster", path: "/v2/kubernetes/clusters/" + nobodys + "/kubeconfig", can: "download cluster credentials"},
	{scope: "database:view_credentials", path: "/v2/vector-databases/" + nobodys + "/credentials", can: "read database passwords"},
	{scope: "app:access_console", path: "/v2/apps/" + nobodys + "/components/crewlet/exec", can: "open consoles on apps"},
}

// neverProofs are of what no agent may have, nor the atlas. They read, but for one.
//
// A SPACES KEY IS PROVEN BY ITS READ, which DigitalOcean gives with every scope of its kind:
// it writes a refused create of one into the team's audit log as if it had been made.
var neverProofs = []proof{
	{scope: "billing:read", path: "/v2/customers/my/balance", can: "read billing, so it has Full Access or Read Only, or billing is ticked"},
	{scope: "security:read", path: "/v2/security/settings", can: "read the team's stored secrets"},
	{scope: "registry:read", path: "/v2/registry", can: "make credentials for the container registry"},
	{scope: "spaces_key:read", path: "/v2/spaces/keys?per_page=1", can: "reach the access keys of Spaces"},
	{scope: "dedicated_inference_token:read", path: "/v2/dedicated-inferences/" + nobodys + "/tokens", can: "read inference tokens"},
	{"ssh_key:create", http.MethodPost, "/v2/account/keys", "{", "add SSH keys that open Droplets made later"},
}

// errDead is DigitalOcean refusing the token itself.
var errDead = errors.New("DigitalOcean does not accept the token")

// shows is what an answer to p says of its scope.
func (p proof) shows(status int) (bool, error) {
	switch {
	case status == http.StatusForbidden:
		return false, nil
	case status == http.StatusUnauthorized:
		return false, errDead
	case status == http.StatusOK && p.method == "", status == http.StatusBadRequest, status == http.StatusNotFound,
		status == http.StatusUnprocessableEntity:
		return true, nil
	case status >= 200 && status < 300 && p.method != "":
		return false, fmt.Errorf("DigitalOcean did %s %s, which it always refused before: this module needs an update", p.method, p.path)
	}
	return false, fmt.Errorf("DigitalOcean answered %d to the request that shows whether the token has %s", status, p.scope)
}

// abreast is how many proofs of one token go out side by side. The engine takes 32 requests
// at once, and the SDK reads eight agents side by side.
const abreast = 3

// scopes are what a token has, of those that were asked about.
type scopes map[string]bool

// prove asks about each scope of these sets.
func (a api) prove(ctx context.Context, sets ...[]proof) (scopes, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		has   = scopes{}
		first error
		next  = make(chan proof)
	)
	ask := func(p proof) (bool, error) {
		method := p.method
		if method == "" {
			method = http.MethodGet
		}
		resp, err := a.send(ctx, method, p.path, p.body)
		if err != nil {
			return false, err
		}
		_ = resp.Body.Close()
		return p.shows(resp.StatusCode)
	}
	for range abreast {
		wg.Go(func() {
			for p := range next {
				if ctx.Err() != nil {
					continue
				}
				yes, err := ask(p)
				mu.Lock()
				if has[p.scope] = yes; err != nil && first == nil {
					first = err
					stop()
				}
				mu.Unlock()
			}
		})
	}
	for _, set := range sets {
		for _, p := range set {
			next <- p
		}
	}
	close(next)
	wg.Wait()
	if first == nil {
		first = ctx.Err()
	}
	return has, first
}

// missing is the first of these that the token lacks, and holds the first that it has.
func (s scopes) missing(of []proof) *proof { return s.first(of, false) }
func (s scopes) holds(of []proof) *proof   { return s.first(of, true) }

func (s scopes) first(of []proof, has bool) *proof {
	for i := range of {
		if s[of[i].scope] == has {
			return &of[i]
		}
	}
	return nil
}
