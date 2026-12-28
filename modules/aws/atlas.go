package main

import (
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/crewlet/integrations/sdk/go/module"
)

// What the account runs, read as the role that the stack has for it alone: never as the
// provisioner, which reads only IAM, and never as an agent, whose calls CloudTrail names.
//
// ONLY WHAT IS NAMED HERE IS READ OUT OF AN ANSWER. AWS's listings also have tags, a database's
// address and its master user, and records that hold tokens.

// ours is the account that the connection is to, whose key the engine has.
var ours = module.Target{Kind: "vendor_account"}

func rel(as, kind, key string) module.Relation {
	return module.Relation{As: as, To: module.Target{Kind: kind, Key: key}}
}

// lister is the company's account for a listing, where the stack has the role for it.
func lister(run *module.Run, q module.AtlasQuestion) (account, error) {
	a := accountOf(run, q.Question)
	switch {
	case !q.Company.On("atlas_read"):
		return a, &module.Refused{Said: "The account is not read for the atlas, since See more in the atlas is off."}
	case !q.Company.Has("stack.atlas"):
		return a, &module.Refused{Said: "The stack has no role for the atlas yet.", Remedy: scriptAgain}
	}
	return a, nil
}

// refusal is err where AWS turned the atlas's role away, as a person is told it.
func (a account) refusal(err error, what string) error {
	f, ok := errors.AsType[*fault](err)
	switch {
	case ok && f.outcome == module.OutcomeRefused:
		return &module.Refused{Said: "AWS did not let Crewlet sign in as " + a.name(atlasRole) + ": " + f.told(), Remedy: scriptAgain}
	case denied(err):
		return &module.Refused{Said: a.name(atlasRole) + " may not list " + what + ": " + f.told(),
			Remedy: scriptAgain + ". If AWS still refuses, a policy of your organization's does"}
	}
	return fmt.Errorf("listing %s: %w", what, err)
}

func accountPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	a, err := lister(run, q)
	if err != nil {
		return module.AtlasAnswer{}, err
	}
	var out struct {
		Aliases []string `xml:"ListAccountAliasesResult>AccountAliases>member"`
	}
	if err := a.get(ctx, "lister_iam", a.iamHost(), iamVersion, "ListAccountAliases", nil, &out); err != nil {
		return module.AtlasAnswer{}, a.refusal(err, "the account's alias")
	}
	is := module.Entry{At: "AccountAliases[0]", Kind: ours.Kind}
	if len(out.Aliases) > 0 {
		is.Says = map[string]string{"account_name": out.Aliases[0]}
	}
	return module.AtlasAnswer{Entries: []module.Entry{is}}, nil
}

// regional is a part that AWS lists in each Region alone. under is what its keys have after
// the vendor's name.
type regional struct {
	what, kind, under string
	list              func(context.Context, account, string) ([]module.Entry, error)
}

// part lists every Region that the account has on. ONE THAT AWS REFUSES KEEPS WHAT THE ATLAS HAS
// OF IT, since an organization can close a Region to every role; anything else that goes wrong
// fails the whole part, which would lose what was not reached.
func (r regional) part(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	a, err := lister(run, q)
	if err != nil {
		return module.AtlasAnswer{}, err
	}
	var on struct {
		Names []string `xml:"regionInfo>item>regionName"`
	}
	if err := a.get(ctx, "lister", a.host("ec2", a.region), ec2Version, "DescribeRegions", nil, &on); err != nil {
		return module.AtlasAnswer{}, a.refusal(err, "the account's Regions")
	}
	regions := tidy(on.Names)
	if len(regions) == 0 {
		return module.AtlasAnswer{}, errors.New("AWS lists no Region for the account")
	}
	out, first := module.AtlasAnswer{Entries: []module.Entry{}}, error(nil)
	for _, region := range regions {
		found, err := r.list(ctx, a, region)
		if denied(err) {
			first = cmp.Or(first, err)
			out.Unread = append(out.Unread, module.Target{Kind: r.kind, Key: within(a, r.under, region)})
			continue
		}
		if err != nil {
			return module.AtlasAnswer{}, a.refusal(err, r.what+" of "+region)
		}
		out.Entries = append(out.Entries, found...)
	}
	if len(out.Unread) == len(regions) {
		return module.AtlasAnswer{}, a.refusal(first, r.what)
	}
	return out, nil
}

// entry is one thing in a Region, by the name that AWS has for it there.
func entry(a account, kind, under, region, id string, says map[string]string) module.Entry {
	is := module.Entry{At: region + "." + under + "[" + id + "]", Kind: kind, Key: within(a, under, region) + "/" + module.KeySegment(id), Says: map[string]string{"region": region},
		Relates: []module.Relation{{As: "belongs_to", To: ours}}}
	for fact, value := range says {
		if value != "" {
			is.Says[fact] = value
		}
	}
	return is
}

// within begins the key of everything of one kind in a Region.
func within(a account, under, region string) string {
	return "aws/" + under + "/" + a.id + "/" + region
}

func (a account) host(service, region string) string {
	return service + "." + region + ".amazonaws.com"
}

const ec2Version = "2016-11-15"

var instances = regional{what: "the instances", kind: "host", under: "instances", list: listInstances}

func listInstances(ctx context.Context, a account, region string) ([]module.Entry, error) {
	var all []module.Entry
	err := pages("the instances of "+region, func(place string) (string, error) {
		var out struct {
			Items []struct {
				ID      string `xml:"instanceId"`
				State   string `xml:"instanceState>name"`
				Private string `xml:"privateIpAddress"`
				Public  string `xml:"ipAddress"`
				Tags    []struct {
					Key   string `xml:"key"`
					Value string `xml:"value"`
				} `xml:"tagSet>item"`
			} `xml:"reservationSet>item>instancesSet>item"`
			Next string `xml:"nextToken"`
		}
		err := a.get(ctx, "lister", a.host("ec2", region), ec2Version, "DescribeInstances", from(url.Values{"MaxResults": {"1000"}}, "NextToken", place), &out)
		for _, i := range out.Items {
			if i.State == "terminated" || i.State == "shutting-down" {
				continue
			}
			name := i.ID
			for _, t := range i.Tags {
				// The console calls an instance by this one. Any other is somebody's own.
				if t.Key == "Name" && strings.TrimSpace(t.Value) != "" {
					name = t.Value
				}
			}
			is := entry(a, "host", "instances", region, i.ID, map[string]string{"name": name})
			all = append(all, is)
			for _, raw := range []string{i.Private, i.Public} {
				if ip, bad := netip.ParseAddr(raw); bad == nil {
					all = append(all, module.Entry{At: is.At, Kind: is.Kind, Key: is.Key, Says: map[string]string{"address": ip.String()}})
				}
			}
		}
		return out.Next, err
	})
	return all, err
}

var databases = regional{what: "the databases", kind: "datastore", under: "databases", list: listDatabases}

func listDatabases(ctx context.Context, a account, region string) ([]module.Entry, error) {
	var all []module.Entry
	err := pages("the databases of "+region, func(place string) (string, error) {
		var out struct {
			Items []struct {
				ID      string `xml:"DBInstanceIdentifier"`
				Engine  string `xml:"Engine"`
				Version string `xml:"EngineVersion"`
				Status  string `xml:"DBInstanceStatus"`
				Port    int    `xml:"Endpoint>Port"`
			} `xml:"DescribeDBInstancesResult>DBInstances>DBInstance"`
			Next string `xml:"DescribeDBInstancesResult>Marker"`
		}
		err := a.get(ctx, "lister", a.host("rds", region), "2014-10-31", "DescribeDBInstances", from(url.Values{"MaxRecords": {"100"}}, "Marker", place), &out)
		for _, d := range out.Items {
			if d.Status == "deleting" {
				continue
			}
			says := map[string]string{"name": d.ID, "engine": engineOf(d.Engine), "engine_version": versionOf(d.Version)}
			if d.Port > 0 {
				says["port"] = strconv.Itoa(d.Port)
			}
			is := entry(a, "datastore", "databases", region, d.ID, says)
			is.Relates = append(is.Relates, module.Relation{As: "runs_on", To: ours})
			all = append(all, is)
		}
		return out.Next, err
	})
	return all, err
}

// engineOf is the atlas's word for what a database runs. Aurora's two are the engines that
// they speak.
func engineOf(name string) string {
	switch name {
	case "":
		return ""
	case "postgres", "aurora-postgresql":
		return "postgres"
	case "mysql", "aurora-mysql":
		return "mysql"
	case "mariadb":
		return "mariadb"
	}
	return "other"
}

// versionOf is the engine's own version, without the build that RDS writes behind some, as in
// 8.0.mysql_aurora.3.05.2.
func versionOf(version string) string {
	if end := strings.IndexFunc(version, func(c rune) bool { return (c < '0' || c > '9') && c != '.' }); end >= 0 {
		version = version[:end]
	}
	return strings.TrimRight(version, ".")
}

var balancers = regional{what: "the load balancers", kind: "host", under: "load_balancers", list: func(ctx context.Context, a account, region string) ([]module.Entry, error) {
	all, err := listBalancers(ctx, a, region)
	var out []module.Entry
	for _, b := range all {
		out = append(out, entry(a, "host", "load_balancers", region, b.Name, map[string]string{"name": b.Name}))
	}
	return out, err
}}

type balancer struct {
	Name  string `xml:"LoadBalancerName"`
	DNS   string `xml:"DNSName"`
	State string `xml:"State>Code"`
}

func listBalancers(ctx context.Context, a account, region string) ([]balancer, error) {
	var all []balancer
	err := pages("the load balancers of "+region, func(place string) (string, error) {
		var out struct {
			Items []balancer `xml:"DescribeLoadBalancersResult>LoadBalancers>member"`
			Next  string     `xml:"DescribeLoadBalancersResult>NextMarker"`
		}
		err := a.get(ctx, "lister", a.host("elasticloadbalancing", region), "2015-12-01", "DescribeLoadBalancers", from(url.Values{"PageSize": {"400"}}, "Marker", place), &out)
		for _, b := range out.Items {
			if b.Name != "" && b.State != "failed" {
				all = append(all, b)
			}
		}
		return out.Next, err
	})
	return all, err
}

var queues = regional{what: "the queues", kind: "queue", under: "queues", list: listQueues}

func listQueues(ctx context.Context, a account, region string) ([]module.Entry, error) {
	var all []module.Entry
	err := pages("the queues of "+region, func(place string) (string, error) {
		var out struct {
			URLs []string `xml:"ListQueuesResult>QueueUrl"`
			Next string   `xml:"ListQueuesResult>NextToken"`
		}
		err := a.get(ctx, "lister", a.host("sqs", region), "2012-11-05", "ListQueues", from(url.Values{"MaxResults": {"1000"}}, "NextToken", place), &out)
		for _, at := range out.URLs {
			name := at[strings.LastIndexByte(at, '/')+1:]
			if name == "" {
				continue
			}
			is := entry(a, "queue", "queues", region, name, map[string]string{"name": name})
			is.Relates = append(is.Relates, module.Relation{As: "runs_on", To: ours})
			all = append(all, is)
		}
		return out.Next, err
	})
	return all, err
}

// bucketsPart has every bucket under the key by which the engine names the one that it keeps
// its own files in, so that the two are one.
func bucketsPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	a, err := lister(run, q)
	if err != nil {
		return module.AtlasAnswer{}, err
	}
	all := []module.Entry{}
	err = pages("the buckets", func(place string) (string, error) {
		var out struct {
			Items []struct {
				Name   string `xml:"Name"`
				Region string `xml:"BucketRegion"`
			} `xml:"Buckets>Bucket"`
			Next string `xml:"ContinuationToken"`
		}
		bad := a.read(ctx, "lister_s3", a.host("s3", a.global), "/", "ListBuckets", from(url.Values{"max-buckets": {"1000"}}, "continuation-token", place), &out)
		for _, b := range out.Items {
			says := map[string]string{"name": b.Name}
			if b.Region != "" {
				says["region"] = b.Region
			}
			all = append(all, module.Entry{At: "buckets[" + b.Name + "]", Kind: "bucket", Key: "s3/" + b.Name, Says: says, Relates: []module.Relation{{As: "belongs_to", To: ours}}})
		}
		return out.Next, bad
	})
	if err != nil {
		return module.AtlasAnswer{}, a.refusal(err, "the buckets")
	}
	return module.AtlasAnswer{Entries: all}, nil
}

// read asks a service whose actions are addresses.
func (a account) read(ctx context.Context, as, host, path, action string, params url.Values, out any) error {
	at := "https://" + host + path
	if len(params) > 0 {
		at += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return err
	}
	return a.send(req, as, action, out)
}

// zone is one that Route 53 serves.
type zone struct {
	ID      string `xml:"Id"` // /hostedzone/ and the id
	Name    string `xml:"Name"`
	Private bool   `xml:"Config>PrivateZone"`
}

// record is a name's records of one type. THE VALUES OF ANY OTHER THAN AN ADDRESS OR A NAME ARE
// NOT DECODED: a TXT record can hold a token.
type record struct {
	Name   string `xml:"Name"`
	Type   string `xml:"Type"`
	Alias  string `xml:"AliasTarget>DNSName"`
	Values []struct {
		Raw []byte `xml:",innerxml"`
	} `xml:"ResourceRecords>ResourceRecord"`
}

func (r record) points() bool { return r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME" }

func (r record) values() []string {
	var all []string
	for _, v := range r.Values {
		var is struct {
			Text string `xml:"Value"`
		}
		if xml.Unmarshal(slices.Concat([]byte("<r>"), v.Raw, []byte("</r>")), &is) == nil && is.Text != "" {
			all = append(all, is.Text)
		}
	}
	return all
}

func (a account) dnsHost() string {
	if a.partition == "aws-us-gov" {
		return "route53.us-gov.amazonaws.com"
	}
	return "route53.amazonaws.com"
}

// dnsPart is every public zone, and the names in it that point somewhere. A PRIVATE ZONE IS LEFT
// OUT: its names answer inside a network alone, and one can be the same as a public name.
func dnsPart(ctx context.Context, run *module.Run, q module.AtlasQuestion) (module.AtlasAnswer, error) {
	a, err := lister(run, q)
	if err != nil {
		return module.AtlasAnswer{}, err
	}
	var zones []zone
	err = pages("the zones", func(place string) (string, error) {
		var out struct {
			Zones []zone `xml:"HostedZones>HostedZone"`
			More  bool   `xml:"IsTruncated"`
			Next  string `xml:"NextMarker"`
		}
		bad := a.read(ctx, "lister_dns", a.dnsHost(), "/2013-04-01/hostedzone", "ListHostedZones", from(url.Values{}, "marker", place), &out)
		for _, z := range out.Zones {
			if !z.Private {
				zones = append(zones, z)
			}
		}
		if !out.More {
			return "", bad
		}
		return out.Next, bad
	})
	if err != nil {
		return module.AtlasAnswer{}, a.refusal(err, "the zones")
	}
	d := names{account: a, all: []module.Entry{}, behind: map[string]map[string]string{}}
	for _, z := range zones {
		d.zones = append(d.zones, wholeName(z.Name))
		d.all = append(d.all, module.Entry{At: "zones[" + z.id() + "]", Kind: "domain", Key: wholeName(z.Name),
			Relates: []module.Relation{{As: "served_by", To: ours}, {As: "belongs_to", To: ours}}})
	}
	for _, z := range zones {
		if err := d.zone(ctx, z); err != nil {
			return module.AtlasAnswer{}, err
		}
	}
	return module.AtlasAnswer{Entries: d.all}, nil
}

func (z zone) id() string { return strings.TrimPrefix(z.ID, "/hostedzone/") }

// names are the names of the account's zones while they are read, and the load balancers that
// one of them points at, by their Regions and their own names in DNS.
type names struct {
	account
	zones  []string
	all    []module.Entry
	behind map[string]map[string]string
}

func (d *names) zone(ctx context.Context, z zone) error {
	next, n := url.Values{}, 0
	return pages("the records of "+wholeName(z.Name), func(string) (string, error) {
		var out struct {
			Records []record `xml:"ResourceRecordSets>ResourceRecordSet"`
			More    bool     `xml:"IsTruncated"`
			Name    string   `xml:"NextRecordName"`
			Type    string   `xml:"NextRecordType"`
			ID      string   `xml:"NextRecordIdentifier"`
		}
		err := d.read(ctx, "lister_dns", d.dnsHost(), "/2013-04-01/hostedzone/"+url.PathEscape(z.id())+"/rrset", "ListResourceRecordSets", next, &out)
		if err != nil {
			return "", d.refusal(err, "the records of "+wholeName(z.Name))
		}
		for _, r := range out.Records {
			if n++; r.points() {
				if err := d.add(ctx, fmt.Sprintf("zones[%s].records[%d]", z.id(), n-1), wholeName(z.Name), r); err != nil {
					return "", err
				}
			}
		}
		if !out.More {
			return "", nil
		}
		next = url.Values{"name": {out.Name}, "type": {out.Type}}
		if out.ID != "" {
			next.Set("identifier", out.ID)
		}
		return next.Encode(), nil
	})
}

// add puts a record's name on the atlas, with what it points at.
func (d *names) add(ctx context.Context, at, in string, r record) error {
	// Route 53 writes the star of a wildcard as \052.
	name := module.Entry{At: at, Kind: "hostname", Key: wholeName(strings.Replace(r.Name, `\052`, "*", 1)), Relates: []module.Relation{rel("in_zone", "domain", in)}}
	others := []module.Entry{}
	point := func(to module.Entry) {
		name.Relates = append(name.Relates, rel("resolves_to", to.Kind, to.Key))
		others = append(others, to)
	}
	values := r.values()
	if r.Alias != "" {
		values = []string{r.Alias}
	}
	for _, value := range values {
		if r.Alias == "" && r.Type != "CNAME" {
			if ip, err := netip.ParseAddr(strings.TrimSpace(value)); err == nil {
				point(module.Entry{At: at + ".value", Kind: "host", Key: "addr/" + ip.String(), Says: map[string]string{"address": ip.String()}})
			}
			continue
		}
		other := wholeName(value)
		// The console writes an alias to a load balancer so. Both names answer alike.
		if rest, is := strings.CutPrefix(other, "dualstack."); is && balancerIn(rest) != "" {
			other = rest
		}
		key, err := d.balancer(ctx, other)
		if err != nil {
			return err
		}
		if key != "" {
			name.Relates = append(name.Relates, rel("resolves_to", "host", key))
			continue
		}
		to := module.Entry{At: at + ".value", Kind: "hostname", Key: other, Named: true}
		if zone := zoneOf(other, d.zones); zone != "" {
			to.Relates = []module.Relation{rel("in_zone", "domain", zone)}
		}
		point(to)
	}
	d.all = append(append(d.all, name), others...)
	return nil
}

// A load balancer's own name says its Region: name-1.eu-west-1.elb.amazonaws.com, or
// name-1.elb.eu-west-1.amazonaws.com for a network one.
var balancerName = regexp.MustCompile(`^[a-z0-9-]+\.(?:([a-z0-9-]+)\.elb|elb\.([a-z0-9-]+))\.amazonaws\.com$`)

func balancerIn(name string) string {
	if m := balancerName.FindStringSubmatch(name); m != nil {
		return cmp.Or(m[1], m[2])
	}
	return ""
}

// balancer is the key of the account's load balancer that has this name in DNS, and empty where
// it is none, another account's, or in a Region that AWS doesn't let the role read.
func (d *names) balancer(ctx context.Context, name string) (string, error) {
	region := balancerIn(name)
	if region == "" {
		return "", nil
	}
	if d.behind[region] == nil {
		d.behind[region] = map[string]string{}
		all, err := listBalancers(ctx, d.account, region)
		if err != nil && !denied(err) {
			return "", d.refusal(err, "the load balancers of "+region)
		}
		for _, b := range all {
			d.behind[region][wholeName(b.DNS)] = entry(d.account, "host", "load_balancers", region, b.Name, nil).Key
		}
	}
	return d.behind[region][name], nil
}

// wholeName is a name as two are compared.
func wholeName(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

// zoneOf is the nearest of these zones that a name is in or is, and empty for none.
func zoneOf(name string, zones []string) string {
	in := ""
	for _, z := range zones {
		if (name == z || strings.HasSuffix(name, "."+z)) && len(z) > len(in) {
			in = z
		}
	}
	return in
}
