package main

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"
	"github.com/crewlet/integrations/sdk/go/moduletest"
)

// connected is the engine with a connection to c.
func connected(t *testing.T, c *cloudflare) *moduletest.Engine {
	t.Helper()
	engine := moduletest.New(t, "module.yaml", program, c)
	engine.Given["account_id"] = account
	engine.Given["api_token"] = companyToken
	return engine
}

func found(a module.CompanyAnswer) []string {
	var of []string
	for _, f := range a.Found {
		of = append(of, string(f.Kind)+": "+f.Title+": "+f.Said+" "+f.Remedy)
	}
	return of
}

// TestACompanysTokenIsHeldToWhatItHasToDo: what stops everything is refused with what to
// do, and what stops a part is said beside a token that works.
func TestACompanysTokenIsHeldToWhatItHasToDo(t *testing.T) {
	for what, c := range map[string]struct {
		is      func(*cloudflare)
		zones   []string
		refused string   // what it says and what to do, "" where it works
		found   []string // a part of each finding, in order
		facts   string
	}{
		"one that has all it needs": {is: func(*cloudflare) {}, found: []string{"coverage_partial: See more in the atlas: The token can show Workers, Pages projects, R2 buckets and Tunnels as well."}, facts: "2"},
		"one no longer good":        {is: func(c *cloudflare) { delete(c.values, companyToken) }, refused: "no valid Cloudflare API token"},
		"one that is disabled":      {is: func(c *cloudflare) { c.tokens["t-company"].Status = disabled }, refused: "this token is disabled"},
		"one that can't make tokens": {is: func(c *cloudflare) { c.lacks("Account API Tokens Write") },
			refused: "does not hold Account API Tokens: Edit, which it needs"},
		"one that lacks a part of the first level": {is: func(c *cloudflare) { c.lacks("Zone WAF Read", "DNS Read") },
			refused: "No agent can be given a level yet. The company's token does not hold DNS: Read and Zone WAF: Read."},
		"one that lacks a part of the last": {is: func(c *cloudflare) { c.lacks("Zone WAF Write") },
			found: []string{"level_unavailable: The level Secure can't be given: The company's token does not hold Zone WAF: Edit. Add it to the token", "coverage_partial"}, facts: "2"},
		"one that lacks a part of two": {is: func(c *cloudflare) { c.lacks("Response Compression Write") },
			found: []string{"level_unavailable: The level Configure", "coverage_partial"}, facts: "2"},
		"an account without a product": {is: func(c *cloudflare) {
			c.groups = slices.DeleteFunc(c.groups, func(g group) bool { return g.Name == "Account Rule Lists Write" })
		}, found: []string{"level_unavailable: The level Secure can't be given: Cloudflare offers this account no permission Account Rule Lists Write.", "coverage_partial"}, facts: "2"},
		"a zone by a wrong name": {is: func(*cloudflare) {}, zones: []string{"example.com", "exmaple.org"},
			found: []string{"grant_short: Zones not found: The token sees no zone exmaple.org", "coverage_partial"}, facts: "1"},
		"one that may not see what it holds": {is: func(c *cloudflare) { c.hides = true }, facts: "2"},
		"one that may not list the zones": {is: func(c *cloudflare) { c.answers["GET /zones"] = refusal(http.StatusForbidden, 9109, "Unauthorized") },
			refused: "Cloudflare does not let the company's token read the account's zones. Add the permission Zone: Read to the token at Cloudflare"},
		"one that may not look at itself": {is: func(c *cloudflare) {
			c.answers["GET /tokens/verify"] = refusal(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
		}, refused: "Crewlet can't see what the company's token may do: Cloudflare does not let it read its own details in this account. Look whether the account ID is its account's, and add the permission Account API Tokens: Edit to the token at Cloudflare"},
		"one refused with a 400": {is: func(c *cloudflare) {
			c.answers["GET /tokens/verify"] = refusal(http.StatusBadRequest, 6111, "Invalid format for Authorization header")
		}, refused: "no valid Cloudflare API token"},
		"one refused with a 200": {is: func(c *cloudflare) {
			c.answers["GET /tokens/verify"] = refusal(http.StatusOK, 1000, "Invalid API Token")
		},
			refused: "no valid Cloudflare API token"},
	} {
		t.Run(what, func(t *testing.T) {
			vendor := newCloudflare(t, time.Now)
			c.is(vendor)
			engine := connected(t, vendor)
			if c.zones != nil {
				engine.Given["zones"] = c.zones
			}
			got, err := engine.Company(true)
			var refused *module.Refused
			switch {
			case c.refused == "" && err != nil:
				t.Fatal(err)
			case c.refused != "":
				if !errors.As(err, &refused) || !strings.Contains(refused.Said+" "+refused.Remedy, c.refused) {
					t.Errorf("it is refused with %v, want %q", err, c.refused)
				}
				return
			}
			all := found(got)
			if len(all) != len(c.found) || len(got.Facts) != 1 || got.Facts[0].Value != c.facts {
				t.Fatalf("it is found to be %q with %+v, want %q", all, got.Facts, c.found)
			}
			for i, want := range c.found {
				if !strings.HasPrefix(all[i], want) {
					t.Errorf("finding %d is %q, want %q", i, all[i], want)
				}
			}
		})
	}
}

// TestAFaultOfCloudflaresIsNoRefusal: a person can do nothing about it, so the engine
// tries again.
func TestAFaultOfCloudflaresIsNoRefusal(t *testing.T) {
	c := newCloudflare(t, time.Now)
	c.answers["GET /tokens/permission_groups"] = answer{status: http.StatusBadGateway, body: "<html>"}
	var refused *module.Refused
	if _, err := connected(t, c).Company(true); err == nil || errors.As(err, &refused) {
		t.Errorf("an answer of 502 comes to %v", err)
	}
}

// TestAListWithoutAnEndIsAnError, and never the part of it that was read.
func TestAListWithoutAnEndIsAnError(t *testing.T) {
	c := newCloudflare(t, time.Now)
	c.endless = true
	if got, err := connected(t, c).Company(true); err == nil || !strings.Contains(err.Error(), "does not end") {
		t.Errorf("it comes to %+v, %v", got, err)
	}
	_, err := connected(t, c).Atlas("zones")
	if many, ok := errors.AsType[module.TooMany](err); !ok || many != maxPages*aPage {
		t.Errorf("the atlas is told %v", err)
	}
}

// TestEveryPageOfAListIsRead: a zone on the last page is as much the company's.
func TestEveryPageOfAListIsRead(t *testing.T) {
	c := newCloudflare(t, time.Now)
	for i := range 2 * aPage {
		c.zones = append(c.zones, zone{ID: "more" + string(rune('a'+i%26)) + strings.Repeat("x", i/26), Name: "n" + strings.Repeat("a", i) + ".example", Status: active})
	}
	got, err := connected(t, c).Company(true)
	if err != nil || len(got.Facts) != 1 || got.Facts[0].Value != "102" {
		t.Errorf("102 zones are read as %+v, %v", got.Facts, err)
	}
}
