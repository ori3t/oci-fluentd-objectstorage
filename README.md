# oci-fluentd-objectstorage

Fluentd plugin that reads Kubernetes container logs and uploads
them to OCI Object Storage. It authenticates with an OCI instance:
1. principal (default)
2. resource principal authentication.

It also supports the old S3 ( legacy format - dedicated for you dear users, who used the old AWS s3 plugin in the oci ecospace) and the new JSON format 

## Build the image

From the repository root, build the image:

```sh
docker build -t <image-name>:<tag> .
```

## Recommended configuration

For new deployments, use the default `json_array` format with gzip compression.
This stores each Fluentd chunk as a compact JSON array of application records,
with CRI envelopes unwrapped when their `log` field contains JSON. Use a folder
per environment or workload, retain the generated filename, and set a flush
interval that balances delivery delay with object count.

```yaml
env:
  - name: OCI_OS_NAMESPACE
    value: mynamespace
  - name: OCI_OS_BUCKET
    value: application-logs
  - name: OCI_REGION
    value: us-ashburn-1
  - name: OCI_OS_OUTPUT_FOLDER
    value: production/logs
  - name: OCI_OS_OUTPUT_FORMAT
    value: json_array
  - name: OCI_OS_OUTPUT_COMPRESSION
    value: gzip
  - name: OCI_OS_UPLOAD_INTERVAL
    value: 1h
  - name: FLUENTD_LOG_NAMESPACE
    value: payments
  - name: FLUENTD_LOG_CONTAINER
    value: api
```

`legacy_s3` is intended for migration only: use it when a downstream consumer
expects Fluentd S3/out_file-compatible text records. New consumers should read
the JSON-array format.

## Environment variables

### OCI Object Storage and authentication

| Variable | Default | Simple explanation |
| --- | --- | --- |
| `OCI_OS_NAMESPACE` | — **required** | Your OCI Object Storage namespace. |
| `OCI_OS_BUCKET` | — **required** | The bucket where logs are uploaded. |
| `OCI_REGION` | Automatic (obtained from principal)  | The OCI SDK gets the region from the active principal or runtime configuration. Set it to force a region, for example `us-ashburn-1`. |
| `OCI_AUTH_TYPE` | Instance principal | Leave unset for instance-principal authentication. Set it to `resource` for resource-principal authentication. |

### Object content and naming

| Variable | Required | Default | Accepted values / purpose |
| --- | --- | --- | --- |
| `OCI_OS_OUTPUT_FORMAT` | No | `json_array` | Accepted values: `json_array` uploads an array of unwrapped JSON records; `legacy_s3` uploads `timestamp<TAB>tag<TAB>JSON-record` lines for legacy Fluentd S3/out_file consumers. |
| `OCI_OS_OUTPUT_COMPRESSION` | No | `gzip` | Accepted values: `gzip` compresses the object; `none` uploads it uncompressed. |
| `OCI_OS_OUTPUT_FOLDER` | No | `fluentd/logs` | Prefix within the bucket. Leading and trailing `/` characters are ignored. |
| `OCI_OS_OUTPUT_FILE_TEMPLATE` | No | `logs-{timestamp}-{nanos}.json.gz` with gzip; `logs-{timestamp}-{nanos}.json` without compression | Filename template. Supported placeholders: `{timestamp}` (`YYYYMMDDTHHMMSSZ`), `{hostname}`, and `{nanos}`. When set, the template is used unchanged; include `.gz` yourself when applicable. |

Gzip-compressed objects are written with content type `application/gzip`.
Uncompressed JSON arrays use `application/json`; uncompressed legacy records use
`text/plain`.

### Fluentd input and buffering

| Variable | Required | Default | Accepted values / purpose |
| --- | --- | --- | --- |
| `FLUENTD_LOG_GLOB` | One selector is required | — | Explicit, narrow glob for the Kubernetes container log files. It takes precedence over namespace/container selection. |
| `FLUENTD_LOG_NAMESPACE` | With container selector | — | Kubernetes namespace used to construct the log glob. Set it with `FLUENTD_LOG_CONTAINER` when `FLUENTD_LOG_GLOB` is unset. |
| `FLUENTD_LOG_CONTAINER` | With namespace selector | — | Kubernetes container name used to construct the log glob. Set it with `FLUENTD_LOG_NAMESPACE` when `FLUENTD_LOG_GLOB` is unset. |
| `FLUENTD_POS_FILE` | No | `/fluentd/pos/application.log.pos` | Fluentd position file. Persist this path to avoid rereading logs after restart. |
| `FLUENTD_BUFFER_PATH` | No | `/fluentd/buffer/application` | Fluentd file-buffer prefix. Mount this path on persistent node or volume storage. |
| `FLUENTD_BUFFER_CHUNK_LIMIT_SIZE` | No | `8m` | Maximum size of one buffered chunk. |
| `FLUENTD_BUFFER_TOTAL_LIMIT_SIZE` | No | `1g` | Maximum total buffer size on disk. Set this below the available volume capacity. |
| `FLUENTD_BUFFER_OVERFLOW_ACTION` | No | `block` | Action when the buffer is full: `block`, `throw_exception`, or `drop_oldest_chunk`. The default blocks new input rather than silently dropping buffered logs. |
| `OCI_OS_UPLOAD_INTERVAL` | No | `1h` | Fluentd flush interval, such as `1m`, `15m`, `1h`, or `1d`. |

When both `FLUENTD_LOG_NAMESPACE` and `FLUENTD_LOG_CONTAINER` are set, the
entrypoint creates this glob:

```
/var/log/containers/*_<namespace>_<container>-*.log
```

## Operational notes

- Mount the node's `/var/log/containers` directory where the container can
  read it.
- The configured OCI principal needs permission to put objects in the selected
  bucket.
- Empty Fluentd chunks are ignored; no empty object is uploaded.
- Keep `OCI_OS_OUTPUT_FILE_TEMPLATE` at its default unless a downstream system
  requires a specific filename. `{nanos}` prevents name collisions between
  uploads.
