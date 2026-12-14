## Summary

<!-- Concise summary of the feature, statistical improvement, performance optimization, or fix introduced by this PR. -->

## Scope

- [ ] Go Monte Carlo simulation engine (`backend/`)
- [ ] React + TypeScript dashboard (`frontend/`)
- [ ] CI/CD, Docker, or documentation

## Verification Checklist

- [ ] `cd backend && test -z "$(gofmt -l .)" && go vet ./... && go build ./... && go test -race ./...` passes
- [ ] `cd frontend && npm run lint && npm run build` passes with 0 errors
- [ ] Docker image builds cleanly (`backend/Dockerfile`)
