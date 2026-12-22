# Reporting a security issue

Please [report privately to the TFTest maintainers](https://github.com/Excoriate/tftest/security/advisories/new).
Do not file a public issue or attach real Terraform state, plan files, environment
dumps, credentials or provider logs. Include the affected TFTest version or commit,
Go and Terraform versions, expected behavior, impact and a minimal reproduction
using synthetic inputs.

TFTest is pre-1.0. Fixes target the current development branch; there is no
separate backport or guaranteed response schedule. Terraform can execute providers
and contact remote systems. Review the module and its dependencies before running
any plan or lifecycle test. Use isolated state and least-privilege credentials.
