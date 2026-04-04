---
paths:
  - "test/**/*.go"
---


# Testing
- Write **unit tests** using table-driven patterns and parallel execution.
- **Mock external interfaces** cleanly using generated or handwritten mocks.
- Separate **fast unit tests** from slower integration and E2E tests.
- Ensure **test coverage** for every exported function, with behavioral checks.
- Run tests with `go test -v -coverpkg=./... -coverprofile=coverage.out ./...` or use the `test` target in the Makefile.