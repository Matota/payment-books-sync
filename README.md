# Payment-to-books sync

Records Razorpay payments and refunds in Zoho Books without double entries, and lists what does not match.

An online brand collects through Razorpay and keeps its accounts in Zoho Books. Finance matches the two by hand and finds mistakes at month end. This service does the matching as payments happen, and shows people only the exceptions.

**Status:** skeleton. The service has a health check, a pipeline and its AWS setup. It does not receive payments yet.

- [Design](docs/design.md): how it will work, and why
- [Deploy](docs/deploy.md): first-time AWS setup, releases, rollback and cost

## Run it

Needs Go 1.27, or Docker.

```bash
make run                             # http://localhost:8080/healthz
make test
make check                           # formatting and vet; needs Terraform
make image && docker run -p 8080:8080 payment-books-sync
```

`PORT` changes the port. The default is 8080.

## Layout

```
cmd/server/         starts and stops the service
internal/httpapi/   routes and request logs
infra/              AWS setup in Terraform
.github/workflows/  tests on every pull request, deploy from main
```
