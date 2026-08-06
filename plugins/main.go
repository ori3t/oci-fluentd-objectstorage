// Object Storage uploader for Fluentd's exec output plugin.
//
// The program reads the Fluentd chunk file supplied as its first argument,
// unwraps CRI envelopes around application JSON stdout records, and uploads a
// JSON array or legacy Fluentd/S3 out_file records to OCI Object Storage using
// an instance principal by default.
package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"strings"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/common/auth"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
)

const (
	outputFormatJSONArray = "json_array"
	outputFormatLegacyS3  = "legacy_s3"
	compressionGzip       = "gzip"
	compressionNone       = "none"
	defaultLegacyTag      = "iridize.access"
)

func requiredEnv(name string) string {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		log.Fatalf("missing required environment variable %s", name)
	}
	return value
}

func readInput() ([]byte, error) {
	if len(os.Args) != 2 || strings.TrimSpace(os.Args[1]) == "" {
		return nil, fmt.Errorf("usage: %s <fluentd-chunk-file>", os.Args[0])
	}
	return os.ReadFile(os.Args[1])
}

func parseRecords(input []byte) ([]json.RawMessage, error) {
	input = bytes.TrimSpace(input)
	if len(input) == 0 {
		return nil, nil
	}

	var records []json.RawMessage
	if err := json.Unmarshal(input, &records); err == nil {
		return records, nil
	}

	scanner := bufio.NewScanner(bytes.NewReader(input))
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) > 0 {
			records = append(records, append(json.RawMessage(nil), line...))
		}
	}
	return records, scanner.Err()
}

// outputFormatFromEnv returns the serialization format used for uploaded
// objects. OCI_OS_OUTPUT_FORMAT defaults to json_array to preserve the current
// behavior. legacy_s3 emits the format used by Fluentd's S3/out_file plugins:
// RFC3339 timestamp, tag, and JSON record separated by tabs.
func outputFormatFromEnv() (string, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OCI_OS_OUTPUT_FORMAT"))) {
	case "", "json", "json_array", "json-array":
		return outputFormatJSONArray, nil
	case "legacy", "s3", "legacy_s3", "legacy-s3":
		return outputFormatLegacyS3, nil
	default:
		return "", fmt.Errorf("unsupported OCI_OS_OUTPUT_FORMAT %q; supported values: json_array, legacy_s3", os.Getenv("OCI_OS_OUTPUT_FORMAT"))
	}
}

// outputCompressionFromEnv returns the compression applied to uploaded
// objects. OCI_OS_OUTPUT_COMPRESSION defaults to gzip to preserve the current
// behavior; set it to none for an uncompressed object.
func outputCompressionFromEnv() (string, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OCI_OS_OUTPUT_COMPRESSION"))) {
	case "", compressionGzip, "gz", "true":
		return compressionGzip, nil
	case compressionNone, "off", "false", "identity":
		return compressionNone, nil
	default:
		return "", fmt.Errorf("unsupported OCI_OS_OUTPUT_COMPRESSION %q; supported values: gzip, none", os.Getenv("OCI_OS_OUTPUT_COMPRESSION"))
	}
}

func unwrapCRIRecord(raw json.RawMessage) json.RawMessage {
	var event map[string]json.RawMessage
	if json.Unmarshal(raw, &event) != nil {
		return raw
	}
	if record, ok := event["record"]; ok {
		return unwrapCRIRecord(record)
	}

	var line string
	if logField, ok := event["log"]; ok && json.Unmarshal(logField, &line) == nil {
		// CRI log format: <timestamp> <stream> <flag> <application message>
		parts := strings.SplitN(line, " ", 4)
		if len(parts) == 4 && json.Valid([]byte(parts[3])) {
			return json.RawMessage(parts[3])
		}
	}
	return raw
}

func legacyRecordTime(raw json.RawMessage, fallback time.Time) time.Time {
	var event struct {
		Time string `json:"time"`
	}
	if json.Unmarshal(raw, &event) == nil && event.Time != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, event.Time); err == nil {
			return parsed.UTC()
		}
	}
	return fallback.UTC()
}

func legacyS3Payload(records []json.RawMessage, now time.Time) []byte {
	var payload bytes.Buffer
	for _, record := range records {
		payload.WriteString(legacyRecordTime(record, now).Format(time.RFC3339))
		payload.WriteByte('\t')
		payload.WriteString(defaultLegacyTag)
		payload.WriteByte('\t')
		payload.Write(bytes.TrimSpace(record))
		payload.WriteByte('\n')
	}
	return payload.Bytes()
}

func configurationProvider() common.ConfigurationProvider {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OCI_AUTH_TYPE"))) {
	case "resource", "resource_principal", "resourceprincipal":
		provider, err := auth.ResourcePrincipalConfigurationProvider()
		if err != nil {
			log.Fatalf("create resource principal provider: %v", err)
		}
		return provider
	default:
		provider, err := auth.InstancePrincipalConfigurationProvider()
		if err != nil {
			log.Fatalf("create instance principal provider: %v", err)
		}
		return provider
	}
}

func gzipPayload(payload []byte) ([]byte, error) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(payload); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return compressed.Bytes(), nil
}

func outputObjectName(now time.Time, hostname, compression string) string {
	folder := strings.Trim(strings.TrimSpace(os.Getenv("OCI_OS_OUTPUT_FOLDER")), "/")
	if folder == "" {
		folder = "fluentd/logs"
	}

	template := strings.TrimSpace(os.Getenv("OCI_OS_OUTPUT_FILE_TEMPLATE"))
	if template == "" {
		template = "logs-{timestamp}-{nanos}.json"
		if compression == compressionGzip {
			template += ".gz"
		}
	}
	fileName := strings.NewReplacer(
		"{timestamp}", now.Format("20060102T150405Z"),
		"{hostname}", hostname,
		"{nanos}", fmt.Sprintf("%d", now.UnixNano()),
	).Replace(template)
	return path.Join(folder, fileName)
}

func main() {
	input, err := readInput()
	if err != nil {
		log.Fatalf("read Fluentd chunk: %v", err)
	}
	records, err := parseRecords(input)
	if err != nil {
		log.Fatalf("parse Fluentd chunk: %v", err)
	}
	if len(records) == 0 {
		return
	}

	format, err := outputFormatFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	compression, err := outputCompressionFromEnv()
	if err != nil {
		log.Fatal(err)
	}

	now := time.Now().UTC()
	var payload []byte
	switch format {
	case outputFormatJSONArray:
		applicationRecords := make([]json.RawMessage, 0, len(records))
		for _, record := range records {
			applicationRecords = append(applicationRecords, unwrapCRIRecord(record))
		}
		payload, err = json.Marshal(applicationRecords)
		if err != nil {
			log.Fatalf("encode application records: %v", err)
		}
	case outputFormatLegacyS3:
		payload = legacyS3Payload(records, now)
	}
	if compression == compressionGzip {
		payload, err = gzipPayload(payload)
		if err != nil {
			log.Fatalf("compress application records: %v", err)
		}
	}

	client, err := objectstorage.NewObjectStorageClientWithConfigurationProvider(configurationProvider())
	if err != nil {
		log.Fatalf("create Object Storage client: %v", err)
	}
	if region := strings.TrimSpace(os.Getenv("OCI_REGION")); region != "" {
		client.SetRegion(region)
	}

	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "unknown"
	}
	objectName := outputObjectName(now, hostname, compression)
	contentLength := int64(len(payload))
	contentType := "application/json"
	if format == outputFormatLegacyS3 {
		contentType = "text/plain"
	}
	if compression == compressionGzip {
		contentType = "application/gzip"
	}
	_, err = client.PutObject(context.Background(), objectstorage.PutObjectRequest{
		NamespaceName: common.String(requiredEnv("OCI_OS_NAMESPACE")),
		BucketName:    common.String(requiredEnv("OCI_OS_BUCKET")),
		ObjectName:    common.String(objectName),
		PutObjectBody: io.NopCloser(bytes.NewReader(payload)),
		ContentLength: &contentLength,
		ContentType:   &contentType,
	})
	if err != nil {
		log.Fatalf("upload %s: %v", objectName, err)
	}
	log.Printf("uploaded %d records as %s with %s compression to %s", len(records), format, compression, objectName)
}
