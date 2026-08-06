# Build from this directory:
#   docker build -t fluentd-oci-uploader .

FROM golang:1.26.5 AS go-builder

WORKDIR /src

RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates git && \
    rm -rf /var/lib/apt/lists/*

COPY plugins/go.mod plugins/go.sum ./
RUN go mod download

COPY plugins/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
    -o /out/objectstorage-uploader ./main.go

FROM oraclelinux:9

ARG FLUENTD_VERSION=1.16.3
ARG RELEASE_VERSION=1.15.3

LABEL description="Fluentd Oracle Linux Container image for OGL" \
      maintainer="Oracle University IT" \
      vendor="Fluent" \
      version="${RELEASE_VERSION}" \
      org.opencontainers.image.title="Fluentd" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.vendor="Fluent" \
      org.opencontainers.image.version="${RELEASE_VERSION}" \
      org.opencontainers.image.source="https://github.com/fluent/fluentd" \
      org.opencontainers.image.documentation="https://docs.fluentd.org/"

# Ruby is provided by Oracle Linux. Build dependencies remain in this simple
# single runtime stage because Fluentd's native extensions are installed here.
RUN dnf -y install ca-certificates gcc make ruby ruby-devel && \
    update-ca-trust && \
    gem install --no-document \
        "fluentd:${FLUENTD_VERSION}" \
        fluent-plugin-multi-format-parser && \
    gem cleanup && \
    dnf clean all && \
    rm -rf /var/cache/dnf /root/.cache /tmp/* /var/tmp/*

COPY --from=go-builder /out/objectstorage-uploader /fluentd/plugins/objectstorage-uploader
COPY fluent.conf /fluentd/etc/fluent.conf
COPY entrypoint.sh /bin/entrypoint.sh

# for more hardened environments change the FLUENT_UID=0 to some more secure one ...
ENV FLUENT_UID=0 \
    FLUENTD_OPT="" \
    FLUENTD_CONF="fluent.conf"

RUN mkdir -p /fluentd/etc /fluentd/plugins /fluentd/buffer && \
    chmod 0755 /bin/entrypoint.sh /fluentd/plugins/objectstorage-uploader

USER root
ENTRYPOINT ["/bin/entrypoint.sh"]
CMD ["fluentd"]
