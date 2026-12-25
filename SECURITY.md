# Security

## Report a vulnerability

Do not open a public issue for a security problem.

Report it privately on GitHub: open the **Security** tab of the repository and
click **Report a vulnerability**. Only the maintainers can read the report.

Tell us:

- the version (`bullship version`, or the image tag),
- what an attacker can do, and what they need first (for example a client key),
- the steps to reproduce.

We confirm that we got the report, agree on a fix and a release date with you,
and name you in the release notes unless you ask us not to.

## Supported versions

Only the latest release gets security fixes.

## Not vulnerabilities

These are part of the design and documented:

- A client key is public. It is made to be in a browser. It reads the evaluated
  flags of its environment and can open streams up to `BULLSHIP_MAX_STREAMS`.
- The metrics port has no authentication. The chart keeps it inside the
  cluster: the Service is ClusterIP only, and no Ingress or HTTPRoute sends
  traffic to it. With `networkPolicy.enabled`, only the sources in
  `networkPolicy.metricsFrom` can reach it.
- The admin token, and each admin API key without a service account, can do
  everything, including making API keys and users. Roles limit users, groups and
  service accounts, not these keys.
- While the server has no users, it writes a one-time first-admin setup token to
  its log at each start. Who can read the log then can make the first admin user.

## Run it safely

The steps for TLS, the first admin, network rules, keys and audit are in
[Harden a deployment](docs/operations/security.md).

## What the project checks

The `security` workflow runs on each pull request, on `develop` and `main`, and every week:

- `govulncheck` and `npm audit` for known vulnerabilities in the dependencies,
- Trivy for secrets in the files, for unsafe settings in the Dockerfile and the
  chart, and for vulnerabilities in the image,
- CodeQL, dependency review and OpenSSF Scorecard.

Dependabot opens a pull request for each update and each security fix. A version
update waits 7 days after its release. The release workflow publishes only a
commit on `main` on which the `ci` and `security` workflows passed.

## Verify a release

Each image and chart is signed with [cosign](https://github.com/sigstore/cosign)
in keyless mode by the release workflow of this repository, and the image has an
SBOM attestation.

```bash
cosign verify ghcr.io/redcapedev/bullship:0.6.0 \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github\.com/(?i)redcapedev/bullship/\.github/workflows/release\.yml@refs/heads/main$'
```

```bash
cosign verify ghcr.io/redcapedev/charts/bullship:0.6.0 \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github\.com/(?i)redcapedev/bullship/\.github/workflows/release\.yml@refs/heads/main$'
```

`0.1.0` and `0.1.1` were signed under the old name of the organization, by a
workflow that ran on a tag. To verify them, use the image and chart addresses
above with this option:

```bash
  --certificate-identity-regexp '^https://github\.com/(?i)bullship-industries/bullship/\.github/workflows/release\.yml@refs/tags/v'
```
