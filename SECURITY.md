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
- The admin token can do everything, including making API keys.

## Verify a release

Each image and chart is signed with [cosign](https://github.com/sigstore/cosign)
in keyless mode by the release workflow of this repository, and the image has an
SBOM attestation.

```bash
cosign verify ghcr.io/bullship-industries/bullship:0.1.0 \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github\.com/(?i)bullship-industries/bullship/\.github/workflows/release\.yml@refs/tags/v'
```

```bash
cosign verify ghcr.io/bullship-industries/charts/bullship:0.1.0 \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github\.com/(?i)bullship-industries/bullship/\.github/workflows/release\.yml@refs/tags/v'
```
