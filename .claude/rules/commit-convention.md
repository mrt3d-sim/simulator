# Commit convention

- Conventional Commits: `feat(scope):`, `fix(scope):`, `chore:`, `docs:`, `refactor(scope):`, `test(scope):`.
- Subject under 72 chars; one logical change per commit; no `Co-Authored-By`.
- Run `bash ../platform/scripts/check-secrets.sh .` first; it must exit 0. Changes reach `main` by a pull request (`CLAUDE.md`).
