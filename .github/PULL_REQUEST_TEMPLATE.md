## Summary

<!-- Describe what this PR changes and why. -->

## Type of Change

- [ ] Bug fix
- [ ] New feature / enhancement
- [ ] Documentation / GitHub Pages
- [ ] Tests / CI / Build

## Checklist

- [ ] Tests pass locally (`go test -race -count=1 ./...`)
- [ ] No plaintext secrets, tokens, private emails, or local absolute paths introduced
- [ ] If docs were modified, `go test -race -count=1 ./spec/docs` passes (EN/RU heading & fenced block parity preserved)
- [ ] Any write/destructive MCP tool changes enforce `confirm.Gate` and audit logging
