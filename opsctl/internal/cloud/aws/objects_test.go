package aws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	awsssm "github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"

	"github.com/ikigenba/ikigenba/opsctl/internal/cloud"
)

// rejectedObjectURIs are the forms no object operation accepts.
var rejectedObjectURIs = []string{
	"", "bucket/key/", "https://bucket/key/", "s3:bucket/key/", "s3:///key/",
	"s3://user@bucket/key/", "s3://bucket:443/key/", "s3://bucket:/key/", "s3://bucket/key?version=/",
	"s3://bucket/key/?", "s3://bucket/key#fragment/", "s3://bucket/key/#",
}

// openEndpoint returns the production client speaking to handler, trying each
// request once so that no test waits for a retry.
func openEndpoint(t *testing.T, handler http.HandlerFunc) cloud.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	configDir := t.TempDir()
	for key, value := range map[string]string{
		"AWS_CONFIG_FILE": filepath.Join(configDir, "config"), "AWS_SHARED_CREDENTIALS_FILE": filepath.Join(configDir, "credentials"),
		"AWS_PROFILE": "", "AWS_ENDPOINT_URL_S3": server.URL, "AWS_ACCESS_KEY_ID": "test-access",
		"AWS_SECRET_ACCESS_KEY": "test-secret", "AWS_SESSION_TOKEN": "", "AWS_EC2_METADATA_DISABLED": "true",
		"AWS_MAX_ATTEMPTS": "1",
	} {
		t.Setenv(key, value)
	}
	opened, err := Open(t.Context(), "us-east-2")
	if err != nil {
		t.Fatal(err)
	}
	return opened
}

func listed(key string, size int64, modified time.Time) s3types.Object {
	return s3types.Object{Key: awssdk.String(key), Size: awssdk.Int64(size), LastModified: &modified}
}

// R-6ZGS-39U2 R-70OO-H1KR
func TestListChildrenVisitsEachPageBeforeRequestingTheNext(t *testing.T) {
	modified := time.Date(2026, 12, 29, 1, 2, 3, 0, time.UTC)
	pages := []*awss3.ListObjectsV2Output{
		{
			Contents:       []s3types.Object{listed("a b/", 0, modified), listed("a b/one ?#", 1, modified), listed("a b/two", 2, modified.Add(time.Second))},
			CommonPrefixes: []s3types.CommonPrefix{{Prefix: awssdk.String("a b/deeper/")}},
			IsTruncated:    awssdk.Bool(true), NextContinuationToken: awssdk.String("second"),
		},
		{
			CommonPrefixes: []s3types.CommonPrefix{{Prefix: awssdk.String("a b/other/")}},
			Contents:       []s3types.Object{listed("a b/three", 3, modified)},
			IsTruncated:    awssdk.Bool(true), NextContinuationToken: awssdk.String("third"),
		},
		{Contents: []s3types.Object{listed("a b/four", 4, modified)}, IsTruncated: awssdk.Bool(false)},
	}
	all := []cloud.Object{
		{URI: "s3://bucket/a%20b/one%20%3F%23", Size: 1, Modified: modified},
		{URI: "s3://bucket/a%20b/two", Size: 2, Modified: modified.Add(time.Second)},
		{URI: "s3://bucket/a%20b/three", Size: 3, Modified: modified},
		{URI: "s3://bucket/a%20b/four", Size: 4, Modified: modified},
	}
	visitedBefore := []int{0, 2, 3}
	tokens := []string{"", "second", "third"}
	var visited []cloud.Object
	requests, busy := 0, false
	enter := func(what string) func() {
		if busy {
			t.Errorf("%s started while another call was in progress", what)
		}
		busy = true
		return func() { busy = false }
	}
	client := newClient(&fakeS3{list: func(_ context.Context, input *awss3.ListObjectsV2Input) (*awss3.ListObjectsV2Output, error) {
		defer enter("request")()
		if requests == len(pages) {
			t.Fatal("request after the last page")
		}
		if awssdk.ToString(input.Bucket) != "bucket" || awssdk.ToString(input.Prefix) != "a b/" ||
			awssdk.ToString(input.Delimiter) != "/" || awssdk.ToString(input.ContinuationToken) != tokens[requests] {
			t.Errorf("request %d = %#v", requests, input)
		}
		if !slices.Equal(visited, all[:visitedBefore[requests]]) {
			t.Errorf("visited before request %d = %v", requests, visited)
		}
		requests++
		return pages[requests-1], nil
	}}, &fakeSSM{})
	err := client.ListChildren(t.Context(), "s3://bucket/a%20b/", func(object cloud.Object) error {
		defer enter("visit")()
		visited = append(visited, object)
		return nil
	})
	if err != nil || requests != len(pages) || !slices.Equal(visited, all) {
		t.Fatalf("ListChildren = %v after %d requests, visited %v", err, requests, visited)
	}
}

// R-6ZGS-39U2
func TestListChildrenRequestAndEmptyListing(t *testing.T) {
	var queries []url.Values
	body := "<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>"
	client := openEndpoint(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || strings.TrimSuffix(request.URL.Path, "/") != "/bucket.with.dots" {
			t.Errorf("request = %s %s", request.Method, request.URL)
		}
		queries = append(queries, request.URL.Query())
		_, _ = io.WriteString(writer, body)
	})
	var visited []cloud.Object
	visit := func(object cloud.Object) error {
		visited = append(visited, object)
		return nil
	}
	for _, prefix := range []string{"s3://bucket.with.dots/sbx/crm/", "s3://bucket.with.dots/"} {
		if err := client.ListChildren(t.Context(), prefix, visit); err != nil || len(visited) != 0 {
			t.Fatalf("empty ListChildren(%q) = %v, visited %v", prefix, err, visited)
		}
	}
	for index, prefix := range []string{"sbx/crm/", ""} {
		query := queries[index]
		if query.Get("list-type") != "2" || query.Get("prefix") != prefix || query.Get("delimiter") != "/" {
			t.Errorf("query = %v", query)
		}
	}

	body = "<ListBucketResult><IsTruncated>false</IsTruncated>" +
		"<Contents><Key>sbx/crm/a.tar.zst</Key><Size>7</Size><LastModified>2026-12-29T01:02:03.000Z</LastModified></Contents>" +
		"<CommonPrefixes><Prefix>sbx/crm/0000/</Prefix></CommonPrefixes></ListBucketResult>"
	if err := client.ListChildren(t.Context(), "s3://bucket.with.dots/sbx/crm/", visit); err != nil {
		t.Fatal(err)
	}
	same, err := client.ListObjects(t.Context(), "s3://bucket.with.dots/sbx/crm/")
	if err != nil {
		t.Fatal(err)
	}
	want := []cloud.Object{{URI: "s3://bucket.with.dots/sbx/crm/a.tar.zst", Size: 7, Modified: time.Date(2026, 12, 29, 1, 2, 3, 0, time.UTC)}}
	if !reflect.DeepEqual(visited, want) || !reflect.DeepEqual(visited, same) {
		t.Fatalf("visited %v, ListObjects %v, want %v", visited, same, want)
	}
}

// R-6ZGS-39U2
func TestListChildrenRejectsPrefixesWithoutARequest(t *testing.T) {
	client := newClient(&fakeS3{}, &fakeSSM{})
	for _, prefix := range append([]string{"s3://bucket", "s3://bucket/key", "s3://bucket/key%2F"}, rejectedObjectURIs...) {
		err := client.ListChildren(t.Context(), prefix, func(cloud.Object) error {
			t.Errorf("ListChildren(%q) visited an object", prefix)
			return nil
		})
		if err == nil {
			t.Errorf("ListChildren(%q) succeeded", prefix)
		}
	}
}

// R-70OO-H1KR
func TestListChildrenStopsAtVisitError(t *testing.T) {
	stop := errors.New("stop")
	requests, visits := 0, 0
	client := newClient(&fakeS3{list: func(context.Context, *awss3.ListObjectsV2Input) (*awss3.ListObjectsV2Output, error) {
		requests++
		return &awss3.ListObjectsV2Output{
			Contents:    []s3types.Object{listed("p/a", 1, time.Now()), listed("p/b", 1, time.Now()), listed("p/c", 1, time.Now())},
			IsTruncated: awssdk.Bool(true), NextContinuationToken: awssdk.String(fmt.Sprint("token-", requests)),
		}, nil
	}}, &fakeSSM{})
	err := client.ListChildren(t.Context(), "s3://bucket/p/", func(cloud.Object) error {
		visits++
		if visits == 2 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || requests != 1 || visits != 2 {
		t.Fatalf("ListChildren = %v after %d requests and %d visits", err, requests, visits)
	}
}

// R-70OO-H1KR
func TestListChildrenFailsOnABadLaterPage(t *testing.T) {
	now := time.Now()
	transport := errors.New("connection lost")
	bad := func(object s3types.Object) *awss3.ListObjectsV2Output {
		return &awss3.ListObjectsV2Output{Contents: []s3types.Object{object}, IsTruncated: awssdk.Bool(true), NextContinuationToken: awssdk.String("third")}
	}
	for _, test := range []struct {
		name string
		page *awss3.ListObjectsV2Output
		err  error
	}{
		{name: "failed request", err: transport},
		{name: "missing key", page: bad(s3types.Object{Size: awssdk.Int64(1), LastModified: &now})},
		{name: "missing size", page: bad(s3types.Object{Key: awssdk.String("p/b"), LastModified: &now})},
		{name: "missing modification time", page: bad(s3types.Object{Key: awssdk.String("p/b"), Size: awssdk.Int64(1)})},
		{name: "no token", page: &awss3.ListObjectsV2Output{IsTruncated: awssdk.Bool(true)}},
		{name: "empty token", page: &awss3.ListObjectsV2Output{IsTruncated: awssdk.Bool(true), NextContinuationToken: awssdk.String("")}},
		{name: "same token", page: &awss3.ListObjectsV2Output{IsTruncated: awssdk.Bool(true), NextContinuationToken: awssdk.String("second")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			client := newClient(&fakeS3{list: func(context.Context, *awss3.ListObjectsV2Input) (*awss3.ListObjectsV2Output, error) {
				requests++
				if requests == 1 {
					return &awss3.ListObjectsV2Output{Contents: []s3types.Object{listed("p/a", 1, now)}, IsTruncated: awssdk.Bool(true), NextContinuationToken: awssdk.String("second")}, nil
				}
				return test.page, test.err
			}}, &fakeSSM{})
			var visited []string
			err := client.ListChildren(t.Context(), "s3://bucket/p/", func(object cloud.Object) error {
				visited = append(visited, object.URI)
				return nil
			})
			if err == nil || !errors.Is(err, test.err) && test.err != nil || requests != 2 || !slices.Equal(visited, []string{"s3://bucket/p/a"}) {
				t.Fatalf("ListChildren = %v after %d requests, visited %v", err, requests, visited)
			}
		})
	}
}

// R-71WK-UTBG
func TestDeleteObjectDeletesExactlyOneKey(t *testing.T) {
	var requests []string
	client := openEndpoint(t, func(writer http.ResponseWriter, request *http.Request) {
		requests = append(requests, request.Method+" "+request.URL.EscapedPath())
		if request.URL.Query().Has("versionId") {
			t.Errorf("query = %q", request.URL.RawQuery)
		}
		writer.WriteHeader(http.StatusNoContent)
	})
	if err := client.DeleteObject(t.Context(), "s3://bucket.with.dots/sbx/a%20b.zst"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(requests, []string{"DELETE /bucket.with.dots/sbx/a%20b.zst"}) {
		t.Fatalf("requests = %q", requests)
	}

	providerErr := &apiError{code: "AccessDenied", message: "provider response secret"}
	calls := 0
	client = newClient(&fakeS3{delete: func(_ context.Context, input *awss3.DeleteObjectInput) (*awss3.DeleteObjectOutput, error) {
		calls++
		if awssdk.ToString(input.Bucket) != "bucket" || awssdk.ToString(input.Key) != "/a/../b c?#" || input.VersionId != nil {
			t.Errorf("DeleteObject input = %#v", input)
		}
		return nil, providerErr
	}}, &fakeSSM{})
	err := client.DeleteObject(t.Context(), "s3://bucket//a/../b%20c%3F%23")
	if !errors.Is(err, providerErr) || strings.Contains(err.Error(), providerErr.message) || calls != 1 {
		t.Fatalf("refused DeleteObject = %v after %d calls", err, calls)
	}
}

// R-71WK-UTBG R-74CD-MCSU
func TestDeleteAndCopyRejectURIsWithoutARequest(t *testing.T) {
	client := newClient(&fakeS3{}, &fakeSSM{})
	for _, uri := range append([]string{"s3://bucket", "s3://bucket/"}, rejectedObjectURIs...) {
		if err := client.DeleteObject(t.Context(), uri); err == nil {
			t.Errorf("DeleteObject(%q) succeeded", uri)
		}
		if err := client.CopyObject(t.Context(), uri, "s3://bucket/key"); err == nil {
			t.Errorf("CopyObject from %q succeeded", uri)
		}
		if err := client.CopyObject(t.Context(), "s3://bucket/key", uri); err == nil {
			t.Errorf("CopyObject to %q succeeded", uri)
		}
	}
}

// R-74CD-MCSU R-75KA-04JJ
func TestCopyObjectSendsOneBodilessCopy(t *testing.T) {
	requests := 0
	client := openEndpoint(t, func(writer http.ResponseWriter, request *http.Request) {
		requests++
		body, err := io.ReadAll(request.Body)
		if err != nil || len(body) != 0 {
			t.Errorf("body = %q, %v", body, err)
		}
		if request.Method != http.MethodPut || request.URL.EscapedPath() != "/other.bucket/sbx/to%20here.zst" ||
			request.URL.Query().Has("partNumber") || request.URL.Query().Has("uploadId") {
			t.Errorf("request = %s %s", request.Method, request.URL)
		}
		if source := request.Header.Values("X-Amz-Copy-Source"); !slices.Equal(source, []string{"ikigenba.dev/sbx/a%20b%2Bc%3Fd.zst"}) {
			t.Errorf("copy source = %q", source)
		}
		if directive := request.Header.Get("X-Amz-Metadata-Directive"); directive != "" && directive != "COPY" {
			t.Errorf("metadata directive = %q", directive)
		}
		_, _ = io.WriteString(writer, "<CopyObjectResult><ETag>&quot;etag&quot;</ETag></CopyObjectResult>")
	})
	err := client.CopyObject(t.Context(), "s3://ikigenba.dev/sbx/a%20b+c%3Fd.zst", "s3://other.bucket/sbx/to%20here.zst")
	if err != nil || requests != 1 {
		t.Fatalf("CopyObject = %v after %d requests", err, requests)
	}
}

// R-75KA-04JJ
func TestCopyObjectEncodesEverySourceByte(t *testing.T) {
	const literal = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~/"
	var source string
	client := newClient(&fakeS3{copy: func(_ context.Context, input *awss3.CopyObjectInput) (*awss3.CopyObjectOutput, error) {
		source = awssdk.ToString(input.CopySource)
		return &awss3.CopyObjectOutput{CopyObjectResult: &s3types.CopyObjectResult{ETag: awssdk.String("etag")}}, nil
	}}, &fakeSSM{})
	for value := range 256 {
		escaped := fmt.Sprintf("%%%02X", value)
		want := "bucket.dev/k" + escaped
		if strings.Contains(literal, string([]byte{byte(value)})) {
			want = "bucket.dev/k" + string([]byte{byte(value)})
		}
		if err := client.CopyObject(t.Context(), "s3://bucket.dev/k"+escaped, "s3://bucket.dev/to"); err != nil || source != want {
			t.Errorf("byte %#x: copy source = %q, %v, want %q", value, source, err, want)
		}
	}
}

// R-74CD-MCSU R-76S6-DWA8
func TestCopyObjectRequiresACopyResult(t *testing.T) {
	failure := func(code string) string {
		return "<Error><Code>" + code + "</Code><Message>provider response secret</Message></Error>"
	}
	for _, test := range []struct {
		name    string
		status  int
		body    string
		code    string
		missing bool
	}{
		{name: "missing source", status: http.StatusNotFound, body: failure("NoSuchKey"), code: "NoSuchKey", missing: true},
		{name: "missing source in 200", status: http.StatusOK, body: failure("NoSuchKey"), code: "NoSuchKey", missing: true},
		{name: "missing bucket", status: http.StatusNotFound, body: failure("NoSuchBucket"), code: "NoSuchBucket"},
		{name: "denied", status: http.StatusForbidden, body: failure("AccessDenied"), code: "AccessDenied"},
		{name: "source too large", status: http.StatusBadRequest, body: failure("InvalidRequest"), code: "InvalidRequest"},
		{name: "failure in 200", status: http.StatusOK, body: failure("InternalError"), code: "InternalError"},
		{name: "empty 200", status: http.StatusOK},
		{name: "result without ETag", status: http.StatusOK, body: "<CopyObjectResult><LastModified>2026-12-29T01:02:03.000Z</LastModified></CopyObjectResult>"},
		{name: "empty ETag", status: http.StatusOK, body: "<CopyObjectResult><ETag></ETag></CopyObjectResult>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			client := openEndpoint(t, func(writer http.ResponseWriter, _ *http.Request) {
				requests++
				writer.WriteHeader(test.status)
				_, _ = io.WriteString(writer, test.body)
			})
			err := client.CopyObject(t.Context(), "s3://bucket/from", "s3://bucket/to")
			if err == nil || errors.Is(err, cloud.ErrNotFound) != test.missing || strings.Contains(err.Error(), "provider response secret") {
				t.Fatalf("CopyObject = %v", err)
			}
			var cause interface{ ErrorCode() string }
			if test.code != "" && (!errors.As(err, &cause) || cause.ErrorCode() != test.code) {
				t.Fatalf("cause = %v, want %s", cause, test.code)
			}
			if requests != 1 {
				t.Fatalf("requests = %d", requests)
			}
		})
	}
}

// R-6Y8V-PI3D
func TestOnlyMissingResourcesMatchNotFound(t *testing.T) {
	var failure error
	client := newClient(&fakeS3{
		get:  func(context.Context, *awss3.GetObjectInput) (*awss3.GetObjectOutput, error) { return nil, failure },
		copy: func(context.Context, *awss3.CopyObjectInput) (*awss3.CopyObjectOutput, error) { return nil, failure },
	}, &fakeSSM{get: func(context.Context, *awsssm.GetParameterInput) (*awsssm.GetParameterOutput, error) {
		return nil, failure
	}})
	operations := []struct {
		name    string
		missing error
		run     func() error
	}{
		{"GetObject", &s3types.NoSuchKey{}, func() error {
			_, err := client.GetObject(t.Context(), "s3://bucket/key")
			return err
		}},
		{"CopyObject", &apiError{code: "NoSuchKey"}, func() error {
			return client.CopyObject(t.Context(), "s3://bucket/from", "s3://bucket/to")
		}},
		{"ReadSecrets", &ssmtypes.ParameterNotFound{}, func() error {
			_, err := client.ReadSecrets(t.Context(), "/host/app")
			return err
		}},
	}
	for _, operation := range operations {
		for _, test := range []struct {
			failure error
			missing bool
		}{
			{operation.missing, true},
			{&apiError{code: "AccessDenied"}, false},
			{errors.New("connection lost"), false},
		} {
			failure = test.failure
			if err := operation.run(); err == nil || errors.Is(err, cloud.ErrNotFound) != test.missing {
				t.Errorf("%s failing with %#v = %v", operation.name, test.failure, err)
			}
		}
	}
}
