// Package aws implements the cloud boundary with Amazon S3 and SSM.
package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	awsssm "github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"

	"github.com/ikigenba/ikigenba/opsctl/internal/cloud"
)

// PartSize bounds the body bytes held for an upload request.
const PartSize = 16777216

// AbortTimeout bounds cleanup after a failed multipart upload.
const AbortTimeout time.Duration = time.Minute

type s3API interface {
	CreateMultipartUpload(context.Context, *awss3.CreateMultipartUploadInput, ...func(*awss3.Options)) (*awss3.CreateMultipartUploadOutput, error)
	UploadPart(context.Context, *awss3.UploadPartInput, ...func(*awss3.Options)) (*awss3.UploadPartOutput, error)
	CompleteMultipartUpload(context.Context, *awss3.CompleteMultipartUploadInput, ...func(*awss3.Options)) (*awss3.CompleteMultipartUploadOutput, error)
	AbortMultipartUpload(context.Context, *awss3.AbortMultipartUploadInput, ...func(*awss3.Options)) (*awss3.AbortMultipartUploadOutput, error)
	GetObject(context.Context, *awss3.GetObjectInput, ...func(*awss3.Options)) (*awss3.GetObjectOutput, error)
	PutObject(context.Context, *awss3.PutObjectInput, ...func(*awss3.Options)) (*awss3.PutObjectOutput, error)
	ListObjectsV2(context.Context, *awss3.ListObjectsV2Input, ...func(*awss3.Options)) (*awss3.ListObjectsV2Output, error)
	DeleteObject(context.Context, *awss3.DeleteObjectInput, ...func(*awss3.Options)) (*awss3.DeleteObjectOutput, error)
	CopyObject(context.Context, *awss3.CopyObjectInput, ...func(*awss3.Options)) (*awss3.CopyObjectOutput, error)
}

type ssmAPI interface {
	GetParameter(context.Context, *awsssm.GetParameterInput, ...func(*awsssm.Options)) (*awsssm.GetParameterOutput, error)
}

type client struct {
	s3  s3API
	ssm ssmAPI
}

type operationError struct {
	operation string
	cause     error
	sentinel  error
}

func (e *operationError) Error() string {
	return e.operation
}

func (e *operationError) Unwrap() []error {
	return []error{e.sentinel, e.cause}
}

// Open loads the default AWS configuration for region and constructs one
// cloud client backed by S3 and SSM.
func Open(ctx context.Context, region string) (cloud.Client, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, &operationError{operation: "load AWS configuration", cause: err}
	}
	s3Client := awss3.NewFromConfig(cfg, func(options *awss3.Options) {
		options.UsePathStyle = true
	})
	return newClient(s3Client, awsssm.NewFromConfig(cfg)), nil
}

func newClient(s3Client s3API, ssmClient ssmAPI) cloud.Client {
	return &client{s3: s3Client, ssm: ssmClient}
}

func (c *client) GetObject(ctx context.Context, uri string) (io.ReadCloser, error) {
	location, err := parseS3URI(uri, true)
	if err != nil {
		return nil, err
	}
	output, err := c.s3.GetObject(ctx, &awss3.GetObjectInput{
		Bucket: awssdk.String(location.bucket),
		Key:    awssdk.String(location.key),
	})
	if err != nil {
		var notFound *s3types.NoSuchKey
		if errors.As(err, &notFound) {
			return nil, &operationError{operation: "get S3 object: not found", cause: err, sentinel: cloud.ErrNotFound}
		}
		return nil, &operationError{operation: "get S3 object", cause: err}
	}
	if output == nil || output.Body == nil {
		return nil, errors.New("get S3 object: invalid response")
	}
	return output.Body, nil
}

func (c *client) PutObject(ctx context.Context, uri string, body io.Reader) (failure error) {
	location, err := parseS3URI(uri, true)
	if err != nil {
		return err
	}
	buffer := make([]byte, PartSize)
	n, eof, err := readPart(ctx, body, buffer)
	if err != nil {
		return uploadError(err, false)
	}
	var lookahead [1]byte
	var next int
	if !eof {
		next, eof, err = readPart(ctx, body, lookahead[:])
		if err != nil {
			return uploadError(err, false)
		}
	}
	if next == 0 {
		if err := ctx.Err(); err != nil {
			return uploadError(err, false)
		}
		_, err = c.s3.PutObject(ctx, &awss3.PutObjectInput{
			Bucket: awssdk.String(location.bucket), Key: awssdk.String(location.key),
			Body: bytes.NewReader(buffer[:n]), ContentLength: awssdk.Int64(int64(n)), IfNoneMatch: awssdk.String("*"),
		})
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return uploadError(err, true)
	}
	if err := ctx.Err(); err != nil {
		return uploadError(err, false)
	}
	created, err := c.s3.CreateMultipartUpload(ctx, &awss3.CreateMultipartUploadInput{
		Bucket: awssdk.String(location.bucket), Key: awssdk.String(location.key), ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32,
	})
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return uploadError(err, false)
	}
	if created == nil || awssdk.ToString(created.UploadId) == "" {
		if ctx.Err() != nil {
			return uploadError(ctx.Err(), false)
		}
		return errors.New("put S3 object: invalid multipart response")
	}
	uploadID := created.UploadId
	defer func() {
		if failure != nil {
			abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), AbortTimeout)
			defer cancel()
			_, _ = c.s3.AbortMultipartUpload(abortCtx, &awss3.AbortMultipartUploadInput{
				Bucket: awssdk.String(location.bucket), Key: awssdk.String(location.key), UploadId: uploadID,
			})
		}
	}()
	var parts []s3types.CompletedPart
	partNumber := int32(1)
	for {
		if err := ctx.Err(); err != nil {
			return uploadError(err, false)
		}
		output, err := c.s3.UploadPart(ctx, &awss3.UploadPartInput{
			Bucket: awssdk.String(location.bucket), Key: awssdk.String(location.key), UploadId: uploadID,
			PartNumber: awssdk.Int32(partNumber), ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32,
			Body: bytes.NewReader(buffer[:n]), ContentLength: awssdk.Int64(int64(n)),
		})
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			return uploadError(err, false)
		}
		if output == nil || awssdk.ToString(output.ETag) == "" || awssdk.ToString(output.ChecksumCRC32) == "" {
			return errors.New("put S3 object: invalid part response")
		}
		parts = append(parts, s3types.CompletedPart{PartNumber: awssdk.Int32(partNumber), ETag: output.ETag, ChecksumCRC32: output.ChecksumCRC32})
		partNumber++
		switch {
		case next != 0:
			buffer[0] = lookahead[0]
			n = next
			next = 0
			if !eof {
				var count int
				count, eof, err = readPart(ctx, body, buffer[n:])
				n += count
			}
		case !eof:
			n, eof, err = readPart(ctx, body, buffer)
		default:
			n = 0
		}
		if err != nil {
			return uploadError(err, false)
		}
		if n == 0 {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return uploadError(err, false)
	}
	_, err = c.s3.CompleteMultipartUpload(ctx, &awss3.CompleteMultipartUploadInput{
		Bucket: awssdk.String(location.bucket), Key: awssdk.String(location.key), UploadId: uploadID,
		IfNoneMatch: awssdk.String("*"), MultipartUpload: &s3types.CompletedMultipartUpload{Parts: parts},
	})
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return uploadError(err, true)
}

// readPart distinguishes a reader's own non-EOF errors from a short final part.
func readPart(ctx context.Context, body io.Reader, buffer []byte) (n int, eof bool, err error) {
	emptyReads := 0
	for n < len(buffer) {
		if err := ctx.Err(); err != nil {
			return n, false, err
		}
		count, readErr := body.Read(buffer[n:])
		n += count
		if ctx.Err() != nil {
			return n, false, ctx.Err()
		}
		if readErr != nil {
			if readErr == io.EOF {
				return n, true, nil
			}
			return n, false, readErr
		}
		if count == 0 {
			emptyReads++
			if emptyReads == 100 {
				return n, false, io.ErrNoProgress
			}
		} else {
			emptyReads = 0
		}
	}
	return n, false, nil
}

func uploadError(err error, conditional bool) error {
	if err == nil {
		return nil
	}
	if conditional && conditionalCollision(err) {
		return &operationError{operation: "put S3 object: already exists", cause: err, sentinel: cloud.ErrAlreadyExists}
	}
	return &operationError{operation: "put S3 object", cause: err}
}

func (c *client) ListObjects(ctx context.Context, prefix string) ([]cloud.Object, error) {
	location, err := parseS3URI(prefix, false)
	if err != nil {
		return nil, err
	}
	input := &awss3.ListObjectsV2Input{
		Bucket: awssdk.String(location.bucket),
		Prefix: awssdk.String(location.key),
	}
	var objects []cloud.Object
	for {
		page, next, err := c.listPage(ctx, input)
		if err != nil {
			return nil, err
		}
		objects = append(objects, page...)
		if next == nil {
			return objects, nil
		}
		input.ContinuationToken = next
	}
}

func (c *client) ListChildren(ctx context.Context, prefix string, visit func(cloud.Object) error) error {
	location, err := parseS3URI(prefix, false)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(prefix, "/") {
		return errors.New("invalid s3 URI: prefix does not end in /")
	}
	input := &awss3.ListObjectsV2Input{
		Bucket:    awssdk.String(location.bucket),
		Prefix:    awssdk.String(location.key),
		Delimiter: awssdk.String("/"),
	}
	own := canonicalS3URI(location.bucket, location.key)
	for {
		page, next, err := c.listPage(ctx, input)
		if err != nil {
			return err
		}
		for _, object := range page {
			if object.URI == own {
				continue
			}
			if err := visit(object); err != nil {
				return err
			}
		}
		if next == nil {
			return nil
		}
		input.ContinuationToken = next
	}
}

// listPage returns one validated page and the token of the page after it,
// which is nil when there is none.
func (c *client) listPage(ctx context.Context, input *awss3.ListObjectsV2Input) ([]cloud.Object, *string, error) {
	output, err := c.s3.ListObjectsV2(ctx, input)
	if err != nil {
		return nil, nil, &operationError{operation: "list S3 objects", cause: err}
	}
	if output == nil {
		return nil, nil, errors.New("list S3 objects: invalid response")
	}
	objects := make([]cloud.Object, 0, len(output.Contents))
	for _, object := range output.Contents {
		if object.Key == nil || object.Size == nil || object.LastModified == nil {
			return nil, nil, errors.New("list S3 objects: invalid response")
		}
		objects = append(objects, cloud.Object{
			URI:      canonicalS3URI(awssdk.ToString(input.Bucket), *object.Key),
			Size:     *object.Size,
			Modified: *object.LastModified,
		})
	}
	if !awssdk.ToBool(output.IsTruncated) {
		return objects, nil, nil
	}
	next := awssdk.ToString(output.NextContinuationToken)
	if next == "" || next == awssdk.ToString(input.ContinuationToken) {
		return nil, nil, errors.New("list S3 objects: invalid response")
	}
	return objects, &next, nil
}

func (c *client) DeleteObject(ctx context.Context, uri string) error {
	location, err := parseS3URI(uri, true)
	if err != nil {
		return err
	}
	if _, err := c.s3.DeleteObject(ctx, &awss3.DeleteObjectInput{
		Bucket: awssdk.String(location.bucket),
		Key:    awssdk.String(location.key),
	}); err != nil {
		return &operationError{operation: "delete S3 object", cause: err}
	}
	return nil
}

func (c *client) CopyObject(ctx context.Context, source, destination string) error {
	from, err := parseS3URI(source, true)
	if err != nil {
		return err
	}
	to, err := parseS3URI(destination, true)
	if err != nil {
		return err
	}
	output, err := c.s3.CopyObject(ctx, &awss3.CopyObjectInput{
		Bucket:     awssdk.String(to.bucket),
		Key:        awssdk.String(to.key),
		CopySource: awssdk.String(copySource(from)),
	})
	if err != nil {
		var apiError interface{ ErrorCode() string }
		if errors.As(err, &apiError) && apiError.ErrorCode() == "NoSuchKey" {
			return &operationError{operation: "copy S3 object: not found", cause: err, sentinel: cloud.ErrNotFound}
		}
		return &operationError{operation: "copy S3 object", cause: err}
	}
	// The SDK takes an empty 200 answer for success; only an ETag proves a copy.
	if output == nil || output.CopyObjectResult == nil || awssdk.ToString(output.CopyObjectResult.ETag) == "" {
		return errors.New("copy S3 object: invalid response")
	}
	return nil
}

// copySource URL-encodes the source's name, which the SDK leaves to its caller.
func copySource(source s3Location) string {
	var encoded strings.Builder
	encoded.WriteString(source.bucket + "/")
	for _, b := range []byte(source.key) {
		if 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' || strings.IndexByte("-._~/", b) >= 0 {
			encoded.WriteByte(b)
		} else {
			fmt.Fprintf(&encoded, "%%%02X", b)
		}
	}
	return encoded.String()
}

func (c *client) ReadSecrets(ctx context.Context, parameter string) (map[string]string, error) {
	output, err := c.ssm.GetParameter(ctx, &awsssm.GetParameterInput{
		Name:           awssdk.String(parameter),
		WithDecryption: awssdk.Bool(true),
	})
	if err != nil {
		var notFound *ssmtypes.ParameterNotFound
		if errors.As(err, &notFound) {
			return nil, &operationError{operation: fmt.Sprintf("read secret parameter %q: not found", parameter), cause: err, sentinel: cloud.ErrNotFound}
		}
		return nil, &operationError{operation: fmt.Sprintf("read secret parameter %q", parameter), cause: err}
	}
	if output == nil || output.Parameter == nil || output.Parameter.Value == nil {
		return nil, fmt.Errorf("read secret parameter %q: invalid response", parameter)
	}
	secrets, err := decodeSecrets(*output.Parameter.Value)
	if err != nil {
		return nil, fmt.Errorf("read secret parameter %q: invalid secret object", parameter)
	}
	return secrets, nil
}

type s3Location struct {
	bucket string
	key    string
}

func parseS3URI(raw string, requireKey bool) (s3Location, error) {
	parsed, err := url.Parse(raw)
	if err != nil || !parsed.IsAbs() || parsed.Scheme != "s3" || parsed.Opaque != "" ||
		parsed.User != nil || parsed.Host == "" || strings.Contains(parsed.Host, ":") || parsed.Port() != "" ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.Contains(raw, "#") {
		return s3Location{}, errors.New("invalid s3 URI")
	}
	key := parsed.Path
	if len(key) != 0 && key[0] == '/' {
		key = key[1:]
	}
	if requireKey && key == "" {
		return s3Location{}, errors.New("invalid s3 URI: object key is empty")
	}
	return s3Location{bucket: parsed.Host, key: key}, nil
}

func canonicalS3URI(bucket, key string) string {
	return (&url.URL{Scheme: "s3", Host: bucket, Path: "/" + key}).String()
}

func conditionalCollision(err error) bool {
	var apiError interface{ ErrorCode() string }
	if !errors.As(err, &apiError) {
		return false
	}
	var response interface{ HTTPStatusCode() int }
	if !errors.As(err, &response) {
		return false
	}
	return apiError.ErrorCode() == "PreconditionFailed" && response.HTTPStatusCode() == 412 ||
		apiError.ErrorCode() == "ConditionalRequestConflict" && response.HTTPStatusCode() == 409
}

func decodeSecrets(source string) (map[string]string, error) {
	if !utf8.ValidString(source) {
		return nil, errors.New("invalid UTF-8")
	}
	decoder := json.NewDecoder(strings.NewReader(source))
	first, err := decoder.Token()
	if err != nil || first != json.Delim('{') {
		return nil, errors.New("not an object")
	}
	secrets := make(map[string]string)
	for decoder.More() {
		nameToken, tokenErr := decoder.Token()
		if tokenErr != nil {
			return nil, errors.New("invalid object member")
		}
		name, ok := nameToken.(string)
		if !ok {
			return nil, errors.New("invalid object member")
		}
		if _, duplicate := secrets[name]; duplicate {
			return nil, errors.New("duplicate object member")
		}
		valueToken, valueErr := decoder.Token()
		value, ok := valueToken.(string)
		if valueErr != nil || !ok {
			return nil, errors.New("object value is not a string")
		}
		secrets[name] = value
	}
	last, err := decoder.Token()
	if err != nil || last != json.Delim('}') {
		return nil, errors.New("unterminated object")
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing JSON data")
	}
	return secrets, nil
}
