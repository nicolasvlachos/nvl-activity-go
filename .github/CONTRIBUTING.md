# Contributing

Issues and pull requests are welcome.

1. Start with a test that shows the bug or the new behavior. Tests of the public API go in `test/api`.
2. Run `make check`. Set `NVL_TEST_POSTGRES_DSN` to a dedicated PostgreSQL database to include the database tests.
3. Read [docs/security.md](../docs/security.md) before changing permissions, redaction or capture.

The core module uses only the Go standard library and supports Go 1.25. The Laravel Go adapter is a separate module and needs Go 1.27. Never commit secrets or personal data.

Contributions are licensed under the [MIT license](../LICENSE).
