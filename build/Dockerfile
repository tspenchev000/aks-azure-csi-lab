# The build context is goapp/. From the repository root:
#   docker build -f build/Dockerfile goapp
FROM golang:1.25-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/goapp .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/goapp /goapp
EXPOSE 8080
ENTRYPOINT ["/goapp"]
# The app defaults to localhost, which is unreachable from outside the container.
CMD ["-addr", "0.0.0.0:8080"]
