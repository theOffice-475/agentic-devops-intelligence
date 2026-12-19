# Security Policy

## Supported versions

Security fixes are applied to the latest version on the default branch. There
are no supported release branches yet.

## Reporting a vulnerability

Please do not report security vulnerabilities in public issues. Use GitHub's
private vulnerability reporting for this repository. Include affected
components, impact, and reproducible steps without including production
credentials or personal data.

Do not test this project against infrastructure you do not own or have
permission to assess. Remediation is dry-run only by default; never enable a
live action without an explicit allow-list, human approval, and a tested
rollback procedure.

## Deployment security notes

- Never commit `.env` files, Kubernetes Secret manifests containing values,
  cloud credentials, kubeconfigs, or production data.
- Use an external secret manager for shared or production deployments.
- Restrict network access to internal services and terminate TLS at a trusted
  ingress or load balancer.
- The default self-hosted Kubernetes package is a development/demo profile,
  not a high-availability production configuration.
