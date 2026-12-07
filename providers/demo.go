package providers

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"clouds/cloud"
)

type demoS3Object struct {
	key, size string
	days      int
}

// Demo providers implement the full UI against built-in sample data: no
// credentials and no network. Downloads write small local files so the whole
// `g` flow can be explored.

type DemoAWS struct{}

func newDemoAWS() *DemoAWS { return &DemoAWS{} }

// ID implements Impl.
func (d *DemoAWS) ID() string { return "aws" }

// CheckConnection implements Impl.
func (d *DemoAWS) CheckConnection(ctx context.Context) ConnectionInfo {
	return ConnectionInfo{Provider: "aws", State: "demo", Summary: "demo data; no credentials needed", Detail: "The demo catalog uses sample data and makes no AWS calls."}
}

// Catalog implements Impl.
func (d *DemoAWS) Catalog() cloud.Provider {
	return cloud.Provider{
		ID:   "aws",
		Name: "Amazon Web Services (demo)",
		Services: []cloud.Service{
			{ID: "ec2", Name: "EC2 Instances", Fetch: demoEC2},
			{ID: "s3", Name: "S3 Buckets", Fetch: demoS3Buckets},
			{ID: "lambda", Name: "Lambda Functions", Fetch: demoLambda},
			{ID: "rds", Name: "RDS Instances", Fetch: demoRDS},
			{ID: "logs", Name: "CloudWatch Log Groups", Fetch: demoLogGroups},
		},
	}
}

func agoLabel(days int) string {
	return fmt.Sprintf("%dd", days)
}

// demoInstanceAction offers the real start/stop verbs on the sample VMs.
// Sample data is static, so a confirmed action reports the accepted verb
// and that nothing changed.
func demoInstanceAction(state, name string) *cloud.Action {
	var verb string
	switch state {
	case "running":
		verb = "stop"
	case "stopped":
		verb = "start"
	default:
		return nil
	}
	return &cloud.Action{
		Verb: verb,
		Run: func(ctx context.Context, opts cloud.Options) (string, error) {
			return fmt.Sprintf("demo: %s accepted for %s — sample data does not change", verb, name), nil
		},
	}
}

func demoEC2(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	type row struct {
		name, id, state, typ, pub, priv, az string
		days                                int
	}
	rows := []row{
		{"web-1", "i-0a1b2c3d4e5f60001", "running", "t3.micro", "54.210.13.42", "10.0.1.23", "us-east-1a", 2},
		{"web-2", "i-0a1b2c3d4e5f60002", "running", "t3.micro", "54.210.13.77", "10.0.1.24", "us-east-1a", 2},
		{"worker-1", "i-0a1b2c3d4e5f60003", "running", "m5.large", "-", "10.0.2.10", "us-east-1b", 9},
		{"db-replica", "i-0a1b2c3d4e5f60004", "stopped", "r5.xlarge", "-", "10.0.3.5", "us-east-1c", 21},
		{"ci-runner", "i-0a1b2c3d4e5f60005", "running", "c6i.2xlarge", "3.89.44.10", "10.0.2.31", "us-east-1b", 0},
		{"bastion", "i-0a1b2c3d4e5f60006", "running", "t3.nano", "54.210.99.5", "10.0.0.9", "us-east-1a", 143},
	}
	var out []cloud.Resource
	for _, r := range rows {
		launched := "1h"
		if r.days > 0 {
			launched = agoLabel(r.days)
		}
		out = append(out, cloud.Resource{
			Kind: "ec2/instance", Name: r.name, ID: r.id, Region: "us-east-1",
			Fields: []cloud.Field{
				{Key: "STATE", Value: r.state}, {Key: "TYPE", Value: r.typ},
				{Key: "PUBLIC IP", Value: r.pub}, {Key: "PRIVATE IP", Value: r.priv},
				{Key: "AZ", Value: r.az}, {Key: "LAUNCHED", Value: launched},
			},
			Console: "https://console.aws.amazon.com/ec2/home",
			Action:  demoInstanceAction(r.state, r.name),
			Ssh: &cloud.Connect{
				Label:    "ssh",
				NeedAuth: true,
				Prepare: func(ctx context.Context, user, key string) (*cloud.ExecSpec, error) {
					if _, _, err := buildSsh(r.state, r.pub, r.priv, user, key); err != nil {
						return nil, err
					}
					return demoSession("ssh", r.name, r.id), nil
				},
			},
			Ssm: &cloud.Connect{
				Label: "ssm",
				Prepare: func(ctx context.Context, user, key string) (*cloud.ExecSpec, error) {
					if err := checkInstanceState(r.state); err != nil {
						return nil, err
					}
					return demoSession("ssm", r.name, r.id), nil
				},
			},
		})
	}
	return out, nil
}

func demoS3Buckets(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	buckets := []struct {
		name, region string
		days         int
	}{
		{"demo-assets", "us-east-1", 300},
		{"demo-logs-archive", "us-west-2", 640},
		{"demo-backups", "eu-west-1", 31},
	}
	var out []cloud.Resource
	for _, b := range buckets {
		name := b.name
		out = append(out, cloud.Resource{
			Kind: "s3/bucket", Name: name, ID: "s3://" + name, Region: b.region,
			Fields: []cloud.Field{
				{Key: "REGION", Value: b.region},
				{Key: "CREATED", Value: agoLabel(b.days)},
			},
			Console: "https://s3.console.aws.amazon.com/s3/buckets",
			Sub: func(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
				return demoS3Objects(name)
			},
		})
	}
	return out, nil
}

func demoS3Objects(bucket string) ([]cloud.Resource, error) {
	return demoS3Prefix(bucket, "")
}

func demoS3Prefix(bucket, prefix string) ([]cloud.Resource, error) {
	objects := []demoS3Object{
		{"backups/db-2026-09-15.sql", "3.1 MiB", 5},
		{"data/export-2026-09.csv", "1.8 MiB", 0},
		{"data/export-2026-08.csv", "1.7 MiB", 30},
		{"images/logo.png", "84 KiB", 143},
		{"logs/app-2026-09-16.log", "12.4 MiB", 0},
		{"readme.txt", "2 KiB", 365},
	}
	var out []cloud.Resource
	folders := map[string]bool{}
	for _, o := range objects {
		if !strings.HasPrefix(o.key, prefix) {
			continue
		}
		o := o
		relative := strings.TrimPrefix(o.key, prefix)
		if slash := strings.IndexByte(relative, '/'); slash >= 0 {
			folder := prefix + relative[:slash+1]
			if folders[folder] {
				continue
			}
			folders[folder] = true
			folderName := relative[:slash+1]
			folderPrefix := folder
			out = append(out, cloud.Resource{
				Kind: "s3/object", Name: folderName, ID: "0 B",
				Fields: []cloud.Field{{Key: "STORAGE", Value: "-"}, {Key: "MODIFIED", Value: "-"}},
				Detail: fmt.Sprintf("bucket: %s\nprefix: %s", bucket, folderPrefix),
				Sub: func(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
					return demoS3Prefix(bucket, folderPrefix)
				},
				Download: &cloud.Download{
					Label: "s3 folder (demo)",
					Run: func(ctx context.Context, opts cloud.Options, progress func(string)) (string, error) {
						return demoDownloadPrefix(opts, bucket, folderPrefix, objects, progress)
					},
				},
			})
			continue
		}
		days := "1h"
		if o.days > 0 {
			days = agoLabel(o.days)
		}
		out = append(out, cloud.Resource{
			Kind: "s3/object", Name: relative, ID: o.size,
			Fields:  []cloud.Field{{Key: "STORAGE", Value: "STANDARD"}, {Key: "MODIFIED", Value: days}},
			Detail:  fmt.Sprintf("bucket:   %s\nkey:      %s\nsize:     %s", bucket, o.key, o.size),
			Console: fmt.Sprintf("https://s3.console.aws.amazon.com/s3/buckets/%s?prefix=%s", bucket, o.key),
			Download: &cloud.Download{
				Label: "demo object",
				Run: func(ctx context.Context, opts cloud.Options, progress func(string)) (string, error) {
					return demoDownload(opts, bucket, o.key, progress)
				},
			},
		})
	}
	return out, nil
}

func demoDownloadPrefix(opts cloud.Options, bucket, prefix string, objects []demoS3Object, progress func(string)) (string, error) {
	var last string
	for _, o := range objects {
		if !strings.HasPrefix(o.key, prefix) {
			continue
		}
		path, err := demoDownload(opts, bucket, o.key, progress)
		if err != nil {
			return "", err
		}
		last = path
	}
	return last, nil
}

func demoDownload(opts cloud.Options, bucket, key string, progress func(string)) (string, error) {
	target := cloud.SafePath(opts.DownloadDir, bucket, key)
	if err := os.MkdirAll(dirOf(target), 0o755); err != nil {
		return "", err
	}
	progress(fmt.Sprintf("demo payload  %s", key))
	time.Sleep(300 * time.Millisecond)
	if err := os.WriteFile(target, []byte(fmt.Sprintf("demo content for %s/%s\n", bucket, key)), 0o644); err != nil {
		return "", err
	}
	return target, nil
}

func demoLambda(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	rows := []struct {
		name, runtime, mem, timeout string
		days                        int
	}{
		{"api-gateway-proxy", "python3.12", "512 MB", "30s", 0},
		{"image-resizer", "python3.12", "1024 MB", "60s", 12},
		{"nightly-rollup", "nodejs20.x", "256 MB", "900s", 3},
	}
	var out []cloud.Resource
	for _, r := range rows {
		modified := "1h"
		if r.days > 0 {
			modified = agoLabel(r.days)
		}
		out = append(out, cloud.Resource{
			Kind: "lambda/function", Name: r.name, ID: r.name, Region: "us-east-1",
			Fields: []cloud.Field{
				{Key: "RUNTIME", Value: r.runtime}, {Key: "MEMORY", Value: r.mem},
				{Key: "TIMEOUT", Value: r.timeout}, {Key: "MODIFIED", Value: modified},
			},
			Console: "https://console.aws.amazon.com/lambda/home",
		})
	}
	return out, nil
}

func demoRDS(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	rows := []struct {
		name, engine, class, status, endpoint string
		multiAZ                               bool
	}{
		{"prod-pg", "postgres 16.3", "db.r6g.xlarge", "available", "prod-pg.abc123.us-east-1.rds.amazonaws.com", true},
		{"staging-mysql", "mysql 8.0.36", "db.t3.medium", "available", "staging.abc123.us-east-1.rds.amazonaws.com", false},
	}
	var out []cloud.Resource
	for _, r := range rows {
		multiAZ := "no"
		if r.multiAZ {
			multiAZ = "yes"
		}
		out = append(out, cloud.Resource{
			Kind: "rds/instance", Name: r.name, ID: r.name, Region: "us-east-1",
			Fields: []cloud.Field{
				{Key: "STATUS", Value: r.status}, {Key: "ENGINE", Value: r.engine},
				{Key: "CLASS", Value: r.class}, {Key: "ENDPOINT", Value: r.endpoint},
				{Key: "MULTI-AZ", Value: multiAZ},
			},
			Console: "https://console.aws.amazon.com/rds/home",
		})
	}
	return out, nil
}

// demoAwsLog is the sample history of the demo log groups, oldest first.
var demoAwsLog = []struct {
	ago         time.Duration
	msg, stream string
}{
	{180 * time.Second, "POST /v1/orders 201 118ms", "i-04f2a1"},
	{82 * time.Second, "WARN slow query 1.8s table=orders", "i-04f2a2"},
	{65 * time.Second, "GET /v1/users 200 42ms", "i-04f2a1"},
	{60 * time.Second, "GET /healthz 200 3ms", "i-04f2a1"},
}

// demoAwsLive are the request lines a demo follow keeps producing. One is
// long enough to wrap, as real request logs often do.
var demoAwsLive = []string{
	"GET /healthz 200 %dms",
	"GET /v1/users 200 %dms",
	"POST /v1/orders 201 %dms",
	"WARN slow query %dms table=orders",
	"GET /v1/reports/export 200 %dms format=pdf rows=1234 columns=17 filters=status=paid,period=2026-09 trace=4f1a9b8c7d6e5f3a2b1c0d9e8f7a6b5c",
	"GET /v1/orders 200 %dms",
}

func demoLogGroups(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	groups := []struct {
		name, stored string
		retention    int
	}{
		{"/aws/lambda/api-gateway-proxy", "1.2 GiB", 30},
		{"/ecs/worker/prod", "860 MiB", 14},
	}
	var out []cloud.Resource
	for _, g := range groups {
		name := g.name
		out = append(out, cloud.Resource{
			Kind: "logs/group", Name: name, ID: name, Region: "us-east-1",
			Fields: []cloud.Field{
				{Key: "STORED", Value: g.stored},
				{Key: "RETENTION", Value: fmt.Sprintf("%dd", g.retention)},
			},
			Console: "https://console.aws.amazon.com/cloudwatch/home",
			Sub: func(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
				return demoAwsEvents(), nil
			},
			Tail: demoTailGroup(name),
		})
	}
	return out, nil
}

// demoAwsEvents is the sample history as table rows, newest first, stamped
// as if it had just been written.
func demoAwsEvents() []cloud.Resource {
	var rows []cloud.Resource
	now := time.Now()
	for i := len(demoAwsLog) - 1; i >= 0; i-- {
		e := demoAwsLog[i]
		rows = append(rows, demoAwsRow(i, now.Add(-e.ago), e.msg, e.stream))
	}
	return rows
}

// demoAwsRow maps one sample event to a table row.
func demoAwsRow(i int, at time.Time, msg, stream string) cloud.Resource {
	ts := cloud.FmtTS(at)
	return cloud.Resource{
		Kind: "logs/event", Name: cloud.Trunc(msg, 120), ID: fmt.Sprintf("ev-%d", i), Region: "us-east-1",
		Fields: []cloud.Field{{Key: "TIME", Value: ts}, {Key: "STREAM", Value: cloud.Short(stream)}},
		Detail: fmt.Sprintf("stream:   %s\ntime:     %s\n\n%s", stream, ts, msg),
	}
}

// demoTailGroup streams the sample history, then a synthetic line every
// 1.5s until cancelled — enough to exercise the whole follow flow.
func demoTailGroup(group string) *cloud.Tail {
	return &cloud.Tail{
		Label: group,
		Start: func(ctx context.Context, opts cloud.Options, emit func([]cloud.LogLine)) error {
			now := time.Now()
			var seed []cloud.LogLine
			for _, e := range demoAwsLog {
				seed = append(seed, cloud.LogLine{Time: now.Add(-e.ago), Origin: cloud.Short(e.stream), Message: e.msg})
			}
			return demoStream(ctx, seed, emit, func(n int, at time.Time) cloud.LogLine {
				stream := "i-04f2a1"
				if n%3 == 0 {
					stream = "i-04f2a2"
				}
				return cloud.LogLine{
					Time:    at,
					Origin:  stream,
					Message: fmt.Sprintf(demoAwsLive[n%len(demoAwsLive)], 20+(n*37)%380),
				}
			})
		},
	}
}

// demoStream emits the sample history, then a line from next every 1.5s
// until ctx is cancelled.
func demoStream(ctx context.Context, seed []cloud.LogLine, emit func([]cloud.LogLine), next func(n int, at time.Time) cloud.LogLine) error {
	if len(seed) > 0 {
		emit(seed)
	}
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for n := 0; ; n++ {
		select {
		case <-ctx.Done():
			return nil
		case at := <-ticker.C:
			emit([]cloud.LogLine{next(n, at)})
		}
	}
}

// ------------------------------------------------------------------- GCP ---

type DemoGCP struct{}

func newDemoGCP() *DemoGCP { return &DemoGCP{} }

// ID implements Impl.
func (d *DemoGCP) ID() string { return "gcp" }

// CheckConnection implements Impl.
func (d *DemoGCP) CheckConnection(ctx context.Context) ConnectionInfo {
	return ConnectionInfo{Provider: "gcp", State: "demo", Summary: "demo data; no credentials needed", Detail: "The demo catalog uses sample data and makes no GCP calls."}
}

// Catalog implements Impl.
func (d *DemoGCP) Catalog() cloud.Provider {
	return cloud.Provider{
		ID:   "gcp",
		Name: "Google Cloud Platform (demo)",
		Services: []cloud.Service{
			{ID: "gce", Name: "Compute Engine VMs", Alias: "compute", Fetch: demoGCE},
			{ID: "gcs", Name: "GCS Buckets", Fetch: demoGCS},
			{ID: "gke", Name: "GKE Clusters", Fetch: demoGKE},
			{ID: "run", Name: "Cloud Run Services", Fetch: demoRun},
			{ID: "glogs", Name: "Cloud Logging", Fetch: demoGLogs},
		},
	}
}

func demoGCE(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	rows := []struct {
		name, zone, status, typ, ext, inten string
	}{
		{"web-frontend-1", "us-central1-a", "RUNNING", "e2-medium", "34.170.12.5", "10.10.0.2"},
		{"web-frontend-2", "us-central1-b", "RUNNING", "e2-medium", "34.170.12.6", "10.10.1.2"},
		{"batch-worker", "us-central1-a", "TERMINATED", "n2-standard-4", "-", "10.10.2.7"},
		{"db-primary", "us-east1-c", "RUNNING", "db-custom-4-16384", "-", "10.20.0.3"},
	}
	var out []cloud.Resource
	for i, r := range rows {
		out = append(out, cloud.Resource{
			Kind: "gce/instance", Name: r.name, ID: fmt.Sprintf("%d", 1000+i), Region: r.zone,
			Fields: []cloud.Field{
				{Key: "ZONE", Value: r.zone}, {Key: "STATUS", Value: r.status},
				{Key: "TYPE", Value: r.typ}, {Key: "EXTERNAL IP", Value: r.ext},
				{Key: "INTERNAL IP", Value: r.inten},
			},
			Console: "https://console.cloud.google.com/compute/instances",
			Ssh: &cloud.Connect{
				Label: "gcloud ssh",
				Prepare: func(ctx context.Context, user, key string) (*cloud.ExecSpec, error) {
					if err := checkInstanceState(r.status); err != nil {
						return nil, err
					}
					return demoSession("gcloud ssh", r.name, fmt.Sprintf("%d", 1000+i)), nil
				},
			},
		})
	}
	return out, nil
}

func demoGCS(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	return []cloud.Resource{{
		Kind: "gcs/bucket", Name: "demo-assets-gcs", ID: "gs://demo-assets-gcs", Region: "US",
		Fields: []cloud.Field{
			{Key: "LOCATION", Value: "US"}, {Key: "CLASS", Value: "STANDARD"}, {Key: "CREATED", Value: "310d"},
		},
		Console: "https://console.cloud.google.com/storage/browser",
		Sub: func(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
			var out []cloud.Resource
			for _, o := range []struct {
				key, size string
				days      int
			}{
				{"artifacts/app-1.4.2.tar.gz", "220 MiB", 0},
				{"artifacts/app-1.4.1.tar.gz", "219 MiB", 14},
				{"data/users.parquet", "640 MiB", 2},
				{"static/hero.webp", "312 KiB", 60},
			} {
				modified := "1h"
				if o.days > 0 {
					modified = agoLabel(o.days)
				}
				key := o.key
				out = append(out, cloud.Resource{
					Kind: "gcs/object", Name: key, ID: o.size,
					Fields: []cloud.Field{{Key: "STORAGE", Value: "STANDARD"}, {Key: "MODIFIED", Value: modified}},
					Detail: fmt.Sprintf("bucket:   demo-assets-gcs\nkey:      %s\nsize:     %s", key, o.size),
					Download: &cloud.Download{
						Label: "demo object",
						Run: func(ctx context.Context, opts cloud.Options, progress func(string)) (string, error) {
							return demoDownload(opts, "demo-assets-gcs", key, progress)
						},
					},
				})
			}
			return out, nil
		},
	}}, nil
}

func demoGKE(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	return []cloud.Resource{{
		Kind: "gke/cluster", Name: "prod-east", ID: "prod-east", Region: "us-east1",
		Fields: []cloud.Field{
			{Key: "LOCATION", Value: "us-east1"}, {Key: "VERSION", Value: "1.30.5-gke.1"},
			{Key: "STATUS", Value: "RUNNING"}, {Key: "NODES", Value: "12"},
		},
		Console: "https://console.cloud.google.com/kubernetes/clusters",
	}}, nil
}

func demoRun(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	rows := []struct {
		name, region, url, ready string
	}{
		{"checkout-api", "us-central1", "https://checkout-api-abc-uw.a.run.app", "True"},
		{"image-proxy", "us-central1", "https://image-proxy-abc-el.a.run.app", "True"},
	}
	var out []cloud.Resource
	for i, r := range rows {
		out = append(out, cloud.Resource{
			Kind: "run/service", Name: r.name, ID: fmt.Sprintf("uid-%d", i), Region: r.region,
			Fields: []cloud.Field{
				{Key: "REGION", Value: r.region}, {Key: "READY", Value: r.ready}, {Key: "URL", Value: cloud.Trunc(r.url, 48)},
			},
			Console: "https://console.cloud.google.com/run",
			Action: &cloud.Action{
				Verb: "restart",
				Run: func(ctx context.Context, opts cloud.Options) (string, error) {
					return fmt.Sprintf("demo: restart accepted for %s — sample data does not change", r.name), nil
				},
			},
		})
	}
	return out, nil
}

// demoGcpLog is the sample history of the demo logs, oldest first.
var demoGcpLog = []struct {
	ago                time.Duration
	severity, log, msg string
}{
	{301 * time.Second, "INFO", "prod-east", "autoscaling: nodes 12 -> 14"},
	{153 * time.Second, "ERROR", "checkout-api", "payment provider timeout after 30s txn=8842"},
	{72 * time.Second, "WARNING", "image-proxy", "upstream slow response 1.4s retrying"},
	{60 * time.Second, "INFO", "checkout-api", "request completed status=200 latency=42ms"},
}

// demoGcpLogs are the demo project's logs, as the log list shows them.
var demoGcpLogs = []string{"checkout-api", "image-proxy", "prod-east"}

// demoGLogs mirrors the real Cloud Logging shape: a log list whose first row
// covers all logs; Enter drills into recent entries, f follows live.
func demoGLogs(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	out := []cloud.Resource{demoGLogRow("(all logs)", "")}
	for _, name := range demoGcpLogs {
		out = append(out, demoGLogRow(name, name))
	}
	return out, nil
}

// demoGLogRow builds one row of the demo log list; logName "" is (all logs).
func demoGLogRow(display, logName string) cloud.Resource {
	id, detail := "projects/demo", "project:  demo\nscope:    every log in the project"
	if logName != "" {
		id = "projects/demo/logs/" + logName
		detail = "log:      " + id
	}
	return cloud.Resource{
		Kind: "glog/log", Name: display, ID: id, Detail: detail,
		Sub: func(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
			return demoGcpEntries(logName), nil
		},
		Tail: demoTailLog(display, logName),
	}
}

// demoGcpEntries is the sample history as table rows, newest first.
func demoGcpEntries(logName string) []cloud.Resource {
	var rows []cloud.Resource
	now := time.Now()
	for i := len(demoGcpLog) - 1; i >= 0; i-- { // newest first
		e := demoGcpLog[i]
		if logName != "" && e.log != logName {
			continue
		}
		ts := cloud.FmtTS(now.Add(-e.ago))
		rows = append(rows, cloud.Resource{
			Kind: "log/entry", Name: cloud.Trunc(e.msg, 120), ID: fmt.Sprintf("ins-%d", i),
			Fields: []cloud.Field{{Key: "TIME", Value: ts}, {Key: "SEVERITY", Value: e.severity}, {Key: "LOG", Value: e.log}},
			Detail: fmt.Sprintf("log:      %s\ntime:     %s\nseverity: %s\n\n%s", e.log, ts, e.severity, e.msg),
		})
	}
	return rows
}

// demoTailLog streams the sample history of one log (or of all logs), then
// a synthetic entry every 1.5s until cancelled.
func demoTailLog(label, logName string) *cloud.Tail {
	if logName == "" {
		label = "all logs" // parity with the real provider's all-logs follow
	}
	return &cloud.Tail{
		Label: label,
		Start: func(ctx context.Context, opts cloud.Options, emit func([]cloud.LogLine)) error {
			now := time.Now()
			var seed []cloud.LogLine
			for _, e := range demoGcpLog {
				if logName == "" || e.log == logName {
					seed = append(seed, cloud.LogLine{Time: now.Add(-e.ago), Severity: e.severity, Origin: e.log, Message: e.msg})
				}
			}
			return demoStream(ctx, seed, emit, func(n int, at time.Time) cloud.LogLine {
				line := cloud.LogLine{Time: at, Severity: "INFO", Message: fmt.Sprintf("request completed status=200 latency=%dms", 20+(n*53)%300)}
				if logName == "" { // project-wide: say which log each line came from
					line.Origin = demoGcpLogs[n%len(demoGcpLogs)]
				}
				switch n % 5 {
				case 1:
					line.Severity, line.Message = "WARNING", fmt.Sprintf("upstream slow response 1.%ds retrying", 1+n%4)
				case 3:
					line.Severity, line.Message = "ERROR", fmt.Sprintf("payment provider timeout after 30s txn=%d", 8000+n)
				}
				return line
			})
		},
	}
}

// ----------------------------------------------------------------- Azure ---

// DemoAzure is the sample-data Azure backend used with --demo.
type DemoAzure struct{}

func newDemoAzure() *DemoAzure { return &DemoAzure{} }

// ID implements Impl.
func (d *DemoAzure) ID() string { return "azure" }

// CheckConnection implements Impl.
func (d *DemoAzure) CheckConnection(ctx context.Context) ConnectionInfo {
	return ConnectionInfo{Provider: "azure", State: "demo", Summary: "demo data; no credentials needed", Detail: "The demo catalog uses sample data and makes no Azure calls."}
}

// Catalog implements Impl.
func (d *DemoAzure) Catalog() cloud.Provider {
	return cloud.Provider{
		ID:   "azure",
		Name: "Microsoft Azure (demo)",
		Services: []cloud.Service{
			{ID: "vm", Name: "Virtual Machines", Alias: "vms", Fetch: demoAzureVMs},
			{ID: "storage", Name: "Storage Accounts", Alias: "sa", Fetch: demoAzureStorage},
			{ID: "aks", Name: "AKS Clusters", Fetch: demoAzureAKS},
			{ID: "webapp", Name: "Web Apps", Alias: "apps", Fetch: demoAzureWebApps},
		},
	}
}

func demoAzureVMs(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	rows := []struct {
		name, rg, loc, state, size, ip, osName string
	}{
		{"api-edge-1", "prod-compute-rg", "eastus", "running", "Standard_D4s_v5", "10.30.0.4", "Linux"},
		{"api-edge-2", "prod-compute-rg", "eastus", "running", "Standard_D4s_v5", "10.30.0.5", "Linux"},
		{"nightly-etl", "batch-rg", "westus2", "deallocated", "Standard_E4s_v5", "10.31.1.8", "Linux"},
		{"win-admin-jump", "ops-rg", "eastus2", "stopped", "Standard_B2ms", "10.32.0.10", "Windows"},
	}
	out := make([]cloud.Resource, 0, len(rows))
	for _, r := range rows {
		id := fmt.Sprintf("/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/%s/providers/Microsoft.Compute/virtualMachines/%s", r.rg, r.name)
		actState := r.state
		if actState == "deallocated" {
			actState = "stopped"
		}
		out = append(out, cloud.Resource{
			Kind: "azure/vm", Name: r.name, ID: r.rg, Region: r.loc,
			Fields: []cloud.Field{
				{Key: "STATE", Value: r.state},
				{Key: "SIZE", Value: r.size},
				{Key: "PRIVATE IP", Value: r.ip},
				{Key: "OS", Value: r.osName},
			},
			Detail:  fmt.Sprintf("resource id: %s\nlocation:  %s\nsize:      %s", id, r.loc, r.size),
			Console: "https://portal.azure.com",
			Action:  demoInstanceAction(actState, r.name),
		})
	}
	return out, nil
}

func demoAzureStorage(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	id := "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/prod-data-rg/providers/Microsoft.Storage/storageAccounts/demoblobstore"
	return []cloud.Resource{{
		Kind: "azure/storage-account", Name: "demoblobstore", ID: "prod-data-rg", Region: "eastus",
		Fields: []cloud.Field{
			{Key: "STATUS", Value: "Succeeded"},
			{Key: "KIND", Value: "StorageV2"},
			{Key: "SKU", Value: "Standard_LRS"},
		},
		Detail:  fmt.Sprintf("resource id: %s\nkind:       StorageV2\nsku:        Standard_LRS", id),
		Console: "https://portal.azure.com",
		Sub: func(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
			return []cloud.Resource{{
				Kind: "azure/container", Name: "releases", ID: "releases",
				Fields: []cloud.Field{
					{Key: "ACCESS", Value: "None"},
					{Key: "LEASE", Value: "unlocked"},
				},
				Detail:  "account:   demoblobstore\ncontainer: releases",
				Console: "https://portal.azure.com",
				Sub: func(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
					return []cloud.Resource{{
						Kind: "azure/blob", Name: "manifest.json", ID: "1.2 KB",
						Fields: []cloud.Field{
							{Key: "SIZE", Value: "1.2 KB"},
							{Key: "TIER", Value: "Hot"},
							{Key: "MODIFIED", Value: "2026-12-01 09:30"},
						},
						Detail: "account:   demoblobstore\ncontainer: releases\nblob:      manifest.json\nsize:      1.2 KB (1240 B)\ntier:      Hot",
						Download: &cloud.Download{
							Label: "azure blob",
							Run: func(ctx context.Context, opts cloud.Options, progress func(string)) (string, error) {
								return demoDownload(opts, "demoblobstore", "releases/manifest.json", progress)
							},
						},
					}}, nil
				},
			}}, nil
		},
	}}, nil
}

func demoAzureAKS(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	id := "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/prod-aks-rg/providers/Microsoft.ContainerService/managedClusters/prod-aks"
	return []cloud.Resource{{
		Kind: "azure/aks-cluster", Name: "prod-aks", ID: "prod-aks-rg", Region: "eastus",
		Fields: []cloud.Field{
			{Key: "STATUS", Value: "Succeeded"},
			{Key: "VERSION", Value: "1.30.4"},
			{Key: "NODES", Value: "6"},
		},
		Detail:  fmt.Sprintf("resource id: %s", id),
		Console: "https://portal.azure.com",
	}}, nil
}

func demoAzureWebApps(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	id := "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/prod-web-rg/providers/Microsoft.Web/sites/portal-api"
	return []cloud.Resource{{
		Kind: "azure/web-app", Name: "portal-api", ID: "prod-web-rg", Region: "eastus",
		Fields: []cloud.Field{
			{Key: "STATE", Value: "Running"},
			{Key: "KIND", Value: "app,linux"},
			{Key: "HOSTNAME", Value: "portal-api.azurewebsites.net"},
		},
		Detail:  fmt.Sprintf("resource id: %s\nkind:        app,linux", id),
		Console: "https://portal.azure.com",
		Action: &cloud.Action{
			Verb: "restart",
			Run: func(ctx context.Context, opts cloud.Options) (string, error) {
				return "demo: restart accepted for portal-api", nil
			},
		},
	}}, nil
}
