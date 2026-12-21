FROM golang:1.26.12 AS build

WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/kosm-controller ./cmd/kosm-controller
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /kosm-controller ./cmd/kosm-controller

FROM scratch

COPY --from=build /kosm-controller /kosm-controller
USER 65532:65532
ENTRYPOINT ["/kosm-controller"]
