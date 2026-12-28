package main

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/crewlet/integrations/sdk/go/module"
)

const us = "us-east-1"

// running is an account that runs one of everything, and some that is on its way out.
func running(t *testing.T) *amazon {
	a := newAmazon(t)
	maps.Copy(a.listed, map[string]string{
		home + " DescribeInstances ": `<reservationSet><item><instancesSet><item><instanceId>i-1</instanceId><instanceState><name>running</name></instanceState><privateIpAddress>10.0.0.4</privateIpAddress>
			<ipAddress>203.0.113.7</ipAddress><tagSet><item><key>Owner</key><value>ana@example.com</value></item><item><key>Name</key><value>web &amp; api</value></item><item><key>Team</key><value>shop</value></item></tagSet></item>
			<item><instanceId>i-2</instanceId><instanceState><name>terminated</name></instanceState></item></instancesSet></item></reservationSet><nextToken>two</nextToken>`,
		home + " DescribeInstances two": `<reservationSet><item><instancesSet><item><instanceId>i-3</instanceId><instanceState><name>stopped</name></instanceState><tagSet><item><key>Name</key><value> </value></item></tagSet></item></instancesSet></item></reservationSet>`,
		home + " DescribeDBInstances ": `<DescribeDBInstancesResult><DBInstances><DBInstance><DBInstanceIdentifier>shop</DBInstanceIdentifier><Engine>aurora-mysql</Engine><EngineVersion>8.0.mysql_aurora.3.05.2</EngineVersion>
			<DBInstanceStatus>available</DBInstanceStatus><MasterUsername>root-of-shop</MasterUsername><Endpoint><Address>shop.secret-place.example.com</Address><Port>3306</Port></Endpoint></DBInstance>
			<DBInstance><DBInstanceIdentifier>old</DBInstanceIdentifier><DBInstanceStatus>deleting</DBInstanceStatus></DBInstance></DBInstances></DescribeDBInstancesResult>`,
		home + " DescribeLoadBalancers ": `<DescribeLoadBalancersResult><LoadBalancers><member><LoadBalancerName>front</LoadBalancerName><DNSName>front-1a2b.eu-central-1.elb.amazonaws.com</DNSName><State><Code>active</Code></State></member>
			<member><LoadBalancerName>broken</LoadBalancerName><State><Code>failed</Code></State></member></LoadBalancers></DescribeLoadBalancersResult>`,
		us + " ListQueues ":           `<ListQueuesResult><QueueUrl>https://sqs.us-east-1.amazonaws.com/123456789012/mail.fifo</QueueUrl></ListQueuesResult>`,
		us + " ListAllMyBuckets ":     `<Buckets><Bucket><Name>acme-files</Name><BucketRegion>eu-central-1</BucketRegion></Bucket></Buckets><ContinuationToken>more</ContinuationToken>`,
		us + " ListAllMyBuckets more": `<Buckets><Bucket><Name>acme.logs</Name></Bucket></Buckets>`,
		us + " ListAccountAliases ":   `<ListAccountAliasesResult><AccountAliases><member>acme-prod</member></AccountAliases></ListAccountAliasesResult>`,
		us + " ListHostedZones ":      `<HostedZones><HostedZone><Id>/hostedzone/Z1</Id><Name>example.com.</Name><Config><PrivateZone>false</PrivateZone></Config></HostedZone></HostedZones><IsTruncated>true</IsTruncated><NextMarker>Z2</NextMarker>`,
		us + " ListHostedZones Z2":    `<HostedZones><HostedZone><Id>/hostedzone/Z2</Id><Name>inside.example.com.</Name><Config><PrivateZone>true</PrivateZone></Config></HostedZone></HostedZones><IsTruncated>false</IsTruncated>`,
		"ListResourceRecordSets ": `<ResourceRecordSets><ResourceRecordSet><Name>example.com.</Name><Type>TXT</Type><ResourceRecords><ResourceRecord><Value>"a-token-of-somebody"</Value></ResourceRecord></ResourceRecords></ResourceRecordSet>
			<ResourceRecordSet><Name>example.com.</Name><Type>A</Type><AliasTarget><DNSName>dualstack.front-1a2b.eu-central-1.elb.amazonaws.com.</DNSName></AliasTarget></ResourceRecordSet>
			<ResourceRecordSet><Name>\052.example.com.</Name><Type>CNAME</Type><ResourceRecords><ResourceRecord><Value>www.example.com</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></ResourceRecordSets>
			<IsTruncated>true</IsTruncated><NextRecordName>www.example.com.</NextRecordName><NextRecordType>A</NextRecordType>`,
		"ListResourceRecordSets www.example.com.": `<ResourceRecordSets><ResourceRecordSet><Name>www.example.com.</Name><Type>A</Type><ResourceRecords><ResourceRecord><Value>198.51.100.1</Value></ResourceRecord><ResourceRecord><Value>198.51.100.2</Value></ResourceRecord></ResourceRecords></ResourceRecordSet>
			<ResourceRecordSet><Name>old.example.com.</Name><Type>CNAME</Type><ResourceRecords><ResourceRecord><Value>gone-9.elb.us-east-1.amazonaws.com</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></ResourceRecordSets><IsTruncated>false</IsTruncated>`,
	})
	return a
}

// drawn is an entry on one line.
func drawn(e module.Entry) string {
	var says, relates []string
	for _, fact := range slices.Sorted(maps.Keys(e.Says)) {
		says = append(says, fact+"="+e.Says[fact])
	}
	for _, r := range e.Relates {
		relates = append(relates, r.As+" "+r.To.Kind+" "+r.To.Key)
	}
	named := ""
	if e.Named {
		named = " (named)"
	}
	return fmt.Sprintf("%s %s%s | %s | %s", e.Kind, e.Key, named, strings.Join(says, ", "), strings.Join(relates, ", "))
}

// WHAT THE ACCOUNT RUNS, one of everything, in the atlas's words.
func TestWhatTheAccountRuns(t *testing.T) {
	const ours = "vendor_account aws/123456789012"
	for part, want := range map[string][]string{
		"account": {ours + " | account_name=acme-prod | "},
		"instances": {
			"host aws/instances/123456789012/eu-central-1/i-1 | name=web & api, region=eu-central-1 | belongs_to " + ours,
			"host aws/instances/123456789012/eu-central-1/i-1 | address=10.0.0.4 | ",
			"host aws/instances/123456789012/eu-central-1/i-1 | address=203.0.113.7 | ",
			"host aws/instances/123456789012/eu-central-1/i-3 | name=i-3, region=eu-central-1 | belongs_to " + ours,
		},
		"databases":      {"datastore aws/databases/123456789012/eu-central-1/shop | engine=mysql, engine_version=8.0, name=shop, port=3306, region=eu-central-1 | belongs_to " + ours + ", runs_on " + ours},
		"load_balancers": {"host aws/load_balancers/123456789012/eu-central-1/front | name=front, region=eu-central-1 | belongs_to " + ours},
		"queues":         {"queue aws/queues/123456789012/us-east-1/mail.fifo | name=mail.fifo, region=us-east-1 | belongs_to " + ours + ", runs_on " + ours},
		"buckets":        {"bucket s3/acme-files | name=acme-files, region=eu-central-1 | belongs_to " + ours, "bucket s3/acme.logs | name=acme.logs | belongs_to " + ours},
		"dns": {
			"domain example.com |  | served_by " + ours + ", belongs_to " + ours,
			"hostname example.com |  | in_zone domain example.com, resolves_to host aws/load_balancers/123456789012/eu-central-1/front",
			"hostname *.example.com |  | in_zone domain example.com, resolves_to hostname www.example.com",
			"hostname www.example.com (named) |  | in_zone domain example.com",
			"hostname www.example.com |  | in_zone domain example.com, resolves_to host addr/198.51.100.1, resolves_to host addr/198.51.100.2",
			"host addr/198.51.100.1 | address=198.51.100.1 | ",
			"host addr/198.51.100.2 | address=198.51.100.2 | ",
			"hostname old.example.com |  | in_zone domain example.com, resolves_to hostname gone-9.elb.us-east-1.amazonaws.com",
			"hostname gone-9.elb.us-east-1.amazonaws.com (named) |  | ",
		},
	} {
		a := running(t)
		engine := connected(t, a, module.Values{"atlas_read": true})
		before := len(a.asked)
		got, err := engine.Atlas(part)
		if err != nil {
			t.Errorf("%s: %v", part, err)
			continue
		}
		var all []string
		for _, e := range got.Entries {
			all = append(all, drawn(e))
		}
		if !slices.Equal(all, want) || len(got.Unread) > 0 || got.More {
			t.Errorf("%s has\n%s\nwant\n%s", part, strings.Join(all, "\n"), strings.Join(want, "\n"))
		}
		for _, one := range a.asked[before:] {
			if !strings.HasPrefix(one, "atlas ") {
				t.Errorf("%s asked as %q", part, one)
			}
		}
	}
}

// A REGION THAT IS CLOSED KEEPS WHAT THE ATLAS HAS OF IT, and any other failure loses nothing.
func TestARegionThatAWSRefuses(t *testing.T) {
	a := running(t)
	engine := connected(t, a, module.Values{"atlas_read": true})
	for part, c := range map[string]struct{ action, kind string }{
		"instances": {"DescribeInstances", "host"}, "databases": {"DescribeDBInstances", "datastore"}, "load_balancers": {"DescribeLoadBalancers", "host"}, "queues": {"ListQueues", "queue"},
	} {
		a.closed = map[string]bool{us + " " + c.action: true}
		got, err := engine.Atlas(part)
		if want := []module.Target{{Kind: c.kind, Key: "aws/" + part + "/123456789012/us-east-1"}}; err != nil || !slices.Equal(got.Unread, want) {
			t.Errorf("%s: %+v, %v", part, got.Unread, err)
		}
		a.closed[home+" "+c.action] = true
		if _, err := engine.Atlas(part); refusal(err) == nil || !strings.Contains(refusal(err).Said, "crewlet-acme-atlas may not list") {
			t.Errorf("%s, refused in every Region: %v", part, err)
		}
		a.answers = map[string]answer{c.action: {status: http.StatusServiceUnavailable, code: "Broken", said: "Later."}}
		a.closed = map[string]bool{}
		if _, err := engine.Atlas(part); err == nil || refusal(err) != nil {
			t.Errorf("%s, where AWS is down: %v", part, err)
		}
		a.answers = map[string]answer{}
	}

	// A name points at the balancer's own name where the balancers can't be read.
	a.closed = map[string]bool{home + " DescribeLoadBalancers": true}
	got, err := engine.Atlas("dns")
	if err != nil || !slices.ContainsFunc(got.Entries, func(e module.Entry) bool {
		return e.Key == "example.com" && len(e.Relates) == 2 && e.Relates[1].To.Key == "front-1a2b.eu-central-1.elb.amazonaws.com"
	}) {
		t.Errorf("without the load balancers: %+v, %v", got.Entries, err)
	}
}

func TestTheAtlasWithoutItsRole(t *testing.T) {
	a := running(t)
	for want, with := range map[string]module.Values{"See more in the atlas is off": {}, "The stack has no role for the atlas yet.": {"atlas_read": true}} {
		engine := connected(t, a, with)
		if stack := engine.Given.Text("stack"); with.On("atlas_read") {
			engine.Given["stack"] = stack[:strings.LastIndexByte(stack, ',')]
		}
		before := len(a.asked)
		for _, part := range []string{"account", "instances", "buckets", "dns"} {
			if _, err := engine.Atlas(part); refusal(err) == nil || !strings.Contains(refusal(err).Said, want) || len(a.asked) > before {
				t.Errorf("%s: %v after %q, want %s", part, err, a.asked[before:], want)
			}
		}
	}
	engine := connected(t, a, module.Values{"atlas_read": true})
	for part, action := range map[string]string{"account": "ListAccountAliases", "instances": "DescribeRegions", "buckets": "ListAllMyBuckets", "dns": "ListResourceRecordSets"} {
		a.answers = map[string]answer{action: {status: http.StatusForbidden, code: "AccessDenied", said: "A policy says no"}}
		if _, err := engine.Atlas(part); refusal(err) == nil || !strings.Contains(refusal(err).Said, "A policy says no.") || !strings.Contains(refusal(err).Remedy, "your organization") {
			t.Errorf("%s, refused: %v", part, err)
		}
	}
}

func TestAnEnginesNameAndVersion(t *testing.T) {
	for name, want := range map[string]string{"": "", "postgres": "postgres", "aurora-postgresql": "postgres", "mysql": "mysql", "mariadb": "mariadb", "oracle-ee": "other"} {
		if got := engineOf(name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
	for version, want := range map[string]string{"16.3": "16.3", "8.0.mysql_aurora.3.05.2": "8.0", "19.0.0.0.ru-2024-01": "19.0.0.0", "": ""} {
		if got := versionOf(version); got != want {
			t.Errorf("%s is %q, want %q", version, got, want)
		}
	}
	for name, want := range map[string]string{"front-1.eu-west-1.elb.amazonaws.com": "eu-west-1", "net-1.elb.us-east-1.amazonaws.com": "us-east-1", "elb.amazonaws.com": "", "x.eu-west-1.elb.amazonaws.com.example.com": ""} {
		if got := balancerIn(name); got != want {
			t.Errorf("%s is in %q, want %q", name, got, want)
		}
	}
}
