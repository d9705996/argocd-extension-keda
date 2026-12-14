FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN test -z "$(gofmt -l .)" || (gofmt -l . && echo "run gofmt" && exit 1)
RUN go vet ./... && go test ./... && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/keda-argocd-backend .

FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/keda-argocd-backend /keda-argocd-backend
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/keda-argocd-backend"]
