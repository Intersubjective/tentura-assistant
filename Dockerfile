# CI supplies its cached Go build as a named BuildKit context.
ARG SOURCE=build
FROM golang:1.27.5-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd/ cmd/
COPY internal/ internal/
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o /assistant ./cmd/assistant

FROM ${SOURCE} AS artifact
FROM scratch
COPY --from=artifact /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=artifact /assistant /assistant
USER 65532:65532
EXPOSE 8081
ENTRYPOINT ["/assistant"]
