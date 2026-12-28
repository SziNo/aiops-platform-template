# The AIOps example workload's image: one static Go binary on distroless, as a non-root user.
# FAULTY=0.3 builds the "faulty" variant (30 % of the requests fail): the fault scenarios' stand-in for a bad release.
FROM golang:1.27-trixie AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
ARG FAULTY=0
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.defaultErrorRate=${FAULTY}" -o /out/demo .

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/demo /demo
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/demo"]
CMD ["serve"]
