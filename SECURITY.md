# Security Policy

GPUddle is pre-1.0. Security fixes land on `master`; older versions are not patched.

## Reporting a vulnerability

**Please do not open a public issue.** Use **Security → Report a vulnerability** ([direct link](https://github.com/JamshidS/GPUddle/security/advisories/new)) and include what an attacker could do, the affected commit and the steps to reproduce. Never include a real join code.

## What the design promises

- Only machines with the join code can talk to the coordinator, and they accept only its certificate.
- The web panel listens on `127.0.0.1` and never gives the browser the cluster token.
- Files from a job cannot be written outside that job's folder.

Ways around any of these are what we most want to hear about.

## What it does not promise

Every member of a cluster can run programs on all its machines. That is the purpose of the tool, so it is not a vulnerability by itself. Use it with people and networks you trust, and do not expose the port to the internet.
