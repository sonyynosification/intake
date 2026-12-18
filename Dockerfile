FROM golang:1-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/intake . && mkdir /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/intake /intake
# A new named volume copies this folder's owner, so the non-root user can write.
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV DB_PATH=/data/intake.db PORT=8080
EXPOSE 8080
VOLUME /data
ENTRYPOINT ["/intake"]
