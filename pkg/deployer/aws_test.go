package deployer_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/appit-platform/appit/pkg/builder"
	"github.com/appit-platform/appit/pkg/deployer"
	"github.com/appit-platform/appit/pkg/router"
)

// TestRealLambdaWebFunctions deploys a tiny app to real AWS and measures its
// cold start (DECISIONS.md D14). It costs money and needs credentials, so it
// runs only when opted in:
//
//	APPIT_TEST_LAMBDAWEB=1
//	APPIT_TEST_LAMBDAWEB_BUCKET=<versioned bucket that lambda.amazonaws.com can read>
//	APPIT_TEST_LAMBDAWEB_ROLE_ARN=<execution role>
//	AWS_REGION=<a launch region>, plus the usual AWS credentials
func TestRealLambdaWebFunctions(t *testing.T) {
	if os.Getenv("APPIT_TEST_LAMBDAWEB") != "1" {
		t.Skip("set APPIT_TEST_LAMBDAWEB=1 (and bucket/role/region) to deploy to real AWS")
	}
	bucket, role, region := os.Getenv("APPIT_TEST_LAMBDAWEB_BUCKET"), os.Getenv("APPIT_TEST_LAMBDAWEB_ROLE_ARN"), os.Getenv("AWS_REGION")
	if bucket == "" || role == "" || region == "" {
		t.Fatal("APPIT_TEST_LAMBDAWEB_BUCKET, APPIT_TEST_LAMBDAWEB_ROLE_ARN, and AWS_REGION are required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	// A nested entry file verifies the documented bundle-relative entrypoint.
	src := t.TempDir()
	if err := os.Mkdir(filepath.Join(src, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}

	s3c, err := builder.NewS3Client(ctx, region, "")
	if err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	projectID := "prj_test" + hex.EncodeToString(suffix)
	d, err := deployer.New(ctx, region, os.Getenv("LAMBDAWEB_ENDPOINT_URL"), deployer.Config{Bucket: bucket, ExecutionRoleARN: role})
	if err != nil {
		t.Fatal(err)
	}
	projectSlug := strings.ReplaceAll(projectID, "_", "-")
	var routes *router.Router
	if kvs := os.Getenv("APPIT_TEST_ROUTING_KVS_ARN"); kvs != "" {
		routes, err = router.New(ctx, region, kvs, os.Getenv("APPIT_TEST_ROUTING_DISTRIBUTION_ARN"), os.Getenv("APPIT_TEST_ROUTING_DOMAIN"))
		if err != nil {
			t.Fatal(err)
		}
		d.Routes = routes
		t.Cleanup(func() {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := routes.Remove(cleanCtx, projectSlug); err != nil {
				t.Errorf("cleanup route: %v", err)
			}
		})
	}
	databaseURL := os.Getenv("APPIT_TEST_LAMBDAWEB_DATABASE_URL")
	if databaseURL != "" {
		d.Config.NetworkConnectorARN = os.Getenv("APPIT_TEST_LAMBDAWEB_NETWORK_CONNECTOR_ARN")
		if d.Config.NetworkConnectorARN == "" {
			t.Fatal("database test requires a network connector")
		}
		binary, err := os.ReadFile(os.Getenv("APPIT_TEST_LAMBDAWEB_DB_CHECK_BINARY"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, "dbcheck"), binary, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	d.API = &trafficObserver{API: d.API, t: t}
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cfg, err := awsconfig.LoadDefaultConfig(cleanCtx, awsconfig.WithRegion(region))
		if err != nil {
			t.Errorf("cleanup config: %v", err)
			return
		}
		name := deployer.FunctionName(projectID)
		client := lambdaweb.NewFromConfig(cfg)
		var missing *types.ResourceNotFoundException
		if _, err := client.DeleteWebFunction(cleanCtx, &lambdaweb.DeleteWebFunctionInput{FunctionName: aws.String(name)}); err != nil && !errors.As(err, &missing) {
			t.Errorf("cleanup: delete %s: %v", name, err)
			return
		}
		for {
			_, err := client.GetWebFunction(cleanCtx, &lambdaweb.GetWebFunctionInput{FunctionName: aws.String(name)})
			if errors.As(err, &missing) {
				break
			}
			if err != nil || cleanCtx.Err() != nil {
				t.Errorf("cleanup: wait for deletion: %v", err)
				return
			}
			time.Sleep(time.Second)
		}
	})

	var firstRevision, endpointURL string
	for i := 1; i <= 2; i++ {
		deploymentID := fmt.Sprintf("dep_%d", i)
		want := fmt.Sprintf("hello from appit %d", i)
		app := fmt.Sprintf(`require('http').createServer((req,res)=>{
 if(req.url.startsWith('/echo')){let body='';req.on('data',chunk=>body+=chunk);req.on('end',()=>{res.setHeader('Cache-Control','public,max-age=60');res.end(JSON.stringify({project:process.env.FIXTURE_ID||'primary',authorization:req.headers.authorization||'',host:req.headers['x-forwarded-host'],cookie:req.headers.cookie||'',url:req.url,method:req.method,body}));});return;}
 res.end(process.env.FIXTURE_ID||%q);
}).listen(process.env.PORT)`, want)
		if databaseURL != "" {
			want += ": persisted"
			app = fmt.Sprintf("require('http').createServer((req,res)=>require('child_process').execFile('/var/task/dbcheck',['--read'],(error,stdout)=>{res.statusCode=error?500:200;res.end(error?'database connection failed':%q+stdout)})).listen(process.env.PORT)\n", fmt.Sprintf("hello from appit %d: ", i))
		}
		if err := os.WriteFile(filepath.Join(src, "dist", "server.js"), []byte(app), 0o644); err != nil {
			t.Fatal(err)
		}
		var bundle bytes.Buffer
		if err := builder.WriteZip(src, &bundle); err != nil {
			t.Fatal(err)
		}
		key := projectID + "/" + deploymentID + ".zip"
		version, err := builder.NewS3Artifacts(s3c, bucket).Put(ctx, key, &bundle)
		if err != nil {
			t.Fatal(err)
		}
		if version == "" {
			t.Fatal("S3 upload returned no object version")
		}
		t.Cleanup(func() {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := s3c.DeleteObject(cleanCtx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), VersionId: aws.String(version)}); err != nil {
				t.Errorf("cleanup bundle: %v", err)
			}
		})
		var log bytes.Buffer
		res, err := d.Deploy(ctx, deployer.Request{ProjectSlug: projectSlug, ProjectID: projectID, DeploymentID: deploymentID, CommitSHA: strings.Repeat("0", 40),
			ArtifactKey: key, ArtifactVersion: version, Entry: "dist/server.js", Env: func() map[string]string {
				if databaseURL != "" {
					return map[string]string{"DATABASE_URL": databaseURL}
				}
				return nil
			}()}, &log)
		t.Log(log.String())
		if err != nil {
			t.Fatalf("deploy %d: %v", i, err)
		}
		t.Logf("deploy %d first requests: cold %s, warm after switch %s", i, res.ColdResponse, res.FirstResponse)
		if i == 1 {
			firstRevision, endpointURL = res.RevisionID, res.URL
		} else if res.RevisionID == firstRevision || res.URL != endpointURL {
			t.Fatalf("later deploy must create a new revision at the same endpoint: %+v", res)
		}
		client := &http.Client{Timeout: 30 * time.Second}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, res.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		var resp *http.Response
		if routes != nil {
			deadline := time.Now().Add(60 * time.Second)
			for {
				resp, err = client.Do(request)
				if err == nil && resp.StatusCode == 200 {
					break
				}
				if resp != nil {
					resp.Body.Close()
				}
				if time.Now().After(deadline) {
					t.Fatalf("public route did not become reachable: %v", err)
				}
				time.Sleep(time.Second)
			}
		} else {
			resp, err = client.Do(request)
		}
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Logf("deploy %d warm request: HTTP %d in %s", i, resp.StatusCode, time.Since(start))
		if readErr != nil || resp.StatusCode != http.StatusOK || string(body) != want {
			t.Fatalf("got %d %q, read error %v", resp.StatusCode, body, readErr)
		}
		if routes != nil {
			ep, err := d.API.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{FunctionName: aws.String(deployer.FunctionName(projectID)), EndpointName: aws.String(deployer.DefaultEndpointName)})
			if err != nil {
				t.Fatal(err)
			}
			direct, err := client.Get("https://" + aws.ToString(ep.DomainName))
			if err != nil {
				t.Fatal(err)
			}
			direct.Body.Close()
			if direct.StatusCode != 403 {
				t.Fatalf("direct origin status %d", direct.StatusCode)
			}
			if i == 1 && databaseURL == "" {
				secondID := projectID + "b"
				secondSlug := projectSlug + "b"
				t.Cleanup(func() {
					cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					defer cancel()
					routes.Remove(cleanupCtx, secondSlug)
					cfg, err := awsconfig.LoadDefaultConfig(cleanupCtx, awsconfig.WithRegion(region))
					if err != nil {
						t.Error(err)
						return
					}
					_, err = lambdaweb.NewFromConfig(cfg).DeleteWebFunction(cleanupCtx, &lambdaweb.DeleteWebFunctionInput{FunctionName: aws.String(deployer.FunctionName(secondID))})
					if err != nil {
						t.Error(err)
					}
				})
				second, err := d.Deploy(ctx, deployer.Request{ProjectID: secondID, ProjectSlug: secondSlug, DeploymentID: "dep_secondary", ArtifactKey: key, ArtifactVersion: version, Entry: "dist/server.js", Env: map[string]string{"FIXTURE_ID": "secondary"}}, &log)
				if err != nil {
					t.Fatal(err)
				}
				for _, target := range []struct{ url, project, host string }{{res.URL, "primary", projectSlug + "." + routes.Domain}, {second.URL, "secondary", secondSlug + "." + routes.Domain}} {
					for _, token := range []string{"Bearer alpha", "Bearer beta", "Bearer alpha"} {
						for _, method := range []string{"GET", "POST"} {
							req, err := http.NewRequestWithContext(ctx, method, target.url+"/echo?q=tenant", strings.NewReader(func() string {
								if method == "POST" {
									return "posted payload"
								}
								return ""
							}()))
							if err != nil {
								t.Fatal(err)
							}
							req.Header.Set("Authorization", token)
							req.Header.Set("Cookie", "session=owned")
							req.Header.Set("X-Forwarded-Host", "forged.invalid")
							response, err := client.Do(req)
							if err != nil {
								t.Fatal(err)
							}
							var actual struct{ Project, Authorization, Host, Cookie, URL, Method, Body string }
							decodeErr := json.NewDecoder(response.Body).Decode(&actual)
							response.Body.Close()
							if decodeErr != nil || response.StatusCode != 200 || actual.Project != target.project || actual.Authorization != token || actual.Host != target.host || actual.Cookie != "session=owned" || actual.URL != "/echo?q=tenant" || actual.Method != method || actual.Body != func() string {
								if method == "POST" {
									return "posted payload"
								}
								return ""
							}() {
								t.Fatalf("routing/header/body isolation: %+v status%d err%v", actual, response.StatusCode, decodeErr)
							}
						}
					}
				}
				t.Log("Two concurrent projects, viewer authorization, cookies, query, POST bodies and explicit cache isolation verified")
			}
			unknown, err := client.Get("https://unknown-" + projectSlug + "." + routes.Domain)
			if err != nil {
				t.Fatal(err)
			}
			unknown.Body.Close()
			if unknown.StatusCode != 404 || unknown.Header.Get("X-Appit-Route") != "missing" {
				t.Fatalf("unknown route status %d headers %v", unknown.StatusCode, unknown.Header)
			}
			if i == 2 && databaseURL == "" {
				renamedSlug := projectSlug + "-renamed"
				t.Cleanup(func() {
					cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					if err := routes.Remove(cleanupCtx, renamedSlug); err != nil {
						t.Error(err)
					}
				})
				// Reconcile only this test's keys, never other projects in the real store.
				routes.Keys = &scopedRouteKeys{Keys: routes.Keys, Prefix: projectSlug}
				st := store.NewMemStore()
				project := &models.Project{ID: projectID, Slug: renamedSlug}
				if err := st.CreateProject(ctx, project); err != nil {
					t.Fatal(err)
				}
				if err := st.CreateProject(ctx, &models.Project{ID: projectID + "b", Slug: projectSlug + "b"}); err != nil {
					t.Fatal(err)
				}
				completed := time.Now().UTC()
				if err := st.CreateDeployment(ctx, &models.Deployment{ID: "dep_backfill", ProjectID: projectID, Status: models.StatusReady, FunctionARN: res.RevisionARN, DeployedURL: res.URL, CompletedAt: &completed}); err != nil {
					t.Fatal(err)
				}
				if err := routes.Backfill(ctx, st); err != nil {
					t.Fatal(err)
				}
				deployment, err := st.GetDeploymentByID(ctx, "dep_backfill")
				if err != nil || deployment.DeployedURL != "https://"+renamedSlug+"."+routes.Domain || deployment.FunctionARN != res.RevisionARN {
					t.Fatalf("backfill=%+v err%v", deployment, err)
				}
				deadline := time.Now().Add(90 * time.Second)
				for {
					renamed, err := client.Get(deployment.DeployedURL)
					if err != nil {
						t.Fatal(err)
					}
					data, readErr := io.ReadAll(renamed.Body)
					renamed.Body.Close()
					old, err := client.Get(res.URL)
					if err != nil {
						t.Fatal(err)
					}
					old.Body.Close()
					if renamed.StatusCode == 200 && readErr == nil && string(data) == want && old.StatusCode == 404 && old.Header.Get("X-Appit-Route") == "missing" {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("rename did not converge: new%d old%d", renamed.StatusCode, old.StatusCode)
					}
					time.Sleep(time.Second)
				}
				t.Log("Live rename/backfill: new slug serves original function/revision, old slug404, deployment URL reconciled")
			}

		}

	}
}

// Record the service's initial weights before appit explicitly moves traffic.
// This resolves the launch-week question about Disabled auto-deployment.
type trafficObserver struct {
	deployer.API
	t *testing.T
}

func (o *trafficObserver) UpdateWebFunctionEndpoint(ctx context.Context, in *lambdaweb.UpdateWebFunctionEndpointInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.UpdateWebFunctionEndpointOutput, error) {
	ep, err := o.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{FunctionName: in.FunctionName, EndpointName: in.EndpointName})
	if err != nil {
		return nil, err
	}
	weights := make(map[string]int32, len(ep.RevisionWeights))
	for _, weight := range ep.RevisionWeights {
		weights[aws.ToString(weight.RevisionId)] = aws.ToInt32(weight.Weight)
	}
	o.t.Logf("endpoint before explicit switch: auto-deployment=%s, weights=%v", ep.AutoDeploymentMode, weights)
	return o.API.UpdateWebFunctionEndpoint(ctx, in, opts...)
}

type scopedRouteKeys struct {
	router.Keys
	Prefix string
}

func (k *scopedRouteKeys) ListKeys(ctx context.Context, in *cloudfrontkeyvaluestore.ListKeysInput, opts ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.ListKeysOutput, error) {
	out, err := k.Keys.ListKeys(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	filtered := out.Items[:0]
	for _, item := range out.Items {
		if strings.HasPrefix(aws.ToString(item.Key), k.Prefix) {
			filtered = append(filtered, item)
		}
	}
	out.Items = filtered
	return out, nil
}
