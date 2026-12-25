# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
RUN npm install -g pnpm@12
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml* ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/embed.go web/
COPY --from=web /src/web/dist web/dist
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /out/subhub ./cmd/subhub
RUN mkdir -p /out/data

FROM alpine:3
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 1000 subhub
COPY --from=build /out/subhub /usr/local/bin/subhub
COPY --from=build --chown=1000:1000 /out/data /data
COPY LICENSE /usr/share/licenses/subhub/LICENSE
USER 1000
ENV SUBHUB_DATA=/data SUBHUB_LISTEN=:8080
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["subhub"]
CMD ["serve"]
