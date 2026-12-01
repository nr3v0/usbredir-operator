FROM registry.access.redhat.com/ubi9/go-toolset:latest AS builder
USER root
WORKDIR /workspace
ENV GOTOOLCHAIN=auto GOFLAGS=-buildvcs=false CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY api/ api/
COPY cmd/ cmd/
COPY internal/ internal/
RUN go build -trimpath -ldflags="-s -w" -o /usbredir-operator ./cmd

# CentOS Stream rather than UBI: the agent needs the usbredirect tool, which UBI does not carry.
FROM quay.io/centos/centos:stream10-minimal
RUN microdnf -y install usbredir-tools && microdnf clean all
COPY --from=builder /usbredir-operator /usr/local/bin/usbredir-operator
# The manager runs as this user; the agent DaemonSet asks for root itself.
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/usbredir-operator"]
