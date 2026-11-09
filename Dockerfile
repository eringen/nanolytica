FROM --platform=$BUILDPLATFORM node:24-alpine AS assets
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci
COPY fe_src/ fe_src/
COPY templates/ templates/
COPY scripts/ scripts/
COPY static/ static/
COPY tailwind.config.js ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=assets /src/static/ static/
RUN go run github.com/a-h/templ/cmd/templ@v0.3.977 generate
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev
ARG COMMIT=unknown
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -tags=embed -ldflags="-s -w -X main.Version=$VERSION -X main.Commit=$COMMIT" -o /nanolytica .

FROM alpine:3.23
RUN apk add --no-cache ca-certificates && addgroup -g 10001 -S nanolytica && adduser -u 10001 -S -G nanolytica nanolytica
WORKDIR /app
COPY --from=build /nanolytica /app/nanolytica
RUN mkdir /app/data && chown nanolytica:nanolytica /app/data
USER nanolytica
EXPOSE 8080
VOLUME ["/app/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s CMD ["/app/nanolytica", "-health"]
ENTRYPOINT ["/app/nanolytica"]
