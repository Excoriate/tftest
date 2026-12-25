# Changelog

## [0.1.2](https://github.com/Excoriate/tftest/compare/v0.1.1...v0.1.2) (2026-12-25)


### Features

* **cli:** propose cases and check module trees ([44d8f0e](https://github.com/Excoriate/tftest/commit/44d8f0e848f021d619692c5942ac2c8273844a87))
* **contract:** judge rules as the engines do ([f99e22e](https://github.com/Excoriate/tftest/commit/f99e22e9f7709d64b83bd4d453245821e37670ed))
* **contracttest:** test contracts from Go tests ([788a12e](https://github.com/Excoriate/tftest/commit/788a12ed8ed2bb30c2730a3249c41c891c688434))
* find missing cases, verify against real engines and test whole trees ([67638c3](https://github.com/Excoriate/tftest/commit/67638c3dc7716a534d97178def648b029fb1fa13))
* **native:** check cases with either engine ([c3c352e](https://github.com/Excoriate/tftest/commit/c3c352e751269009ee468a172252ab2762c6ecb4))
* **report:** read JSON reports back ([bbd07a2](https://github.com/Excoriate/tftest/commit/bbd07a2e9e8a08ab8b808b0d0d077e3065ec6bc5))
* **ui:** render reports for a terminal ([b16c7f2](https://github.com/Excoriate/tftest/commit/b16c7f2aefb8f6780047e84e7802694f77f0ae0a))


### Bug Fixes

* **action:** keep module paths out of the JSON log ([f1ac4fa](https://github.com/Excoriate/tftest/commit/f1ac4fa888bf79a4c9f412474db945c7916cbe3a))
* **contract:** leave a null in contains undecided ([cefed12](https://github.com/Excoriate/tftest/commit/cefed12c8b0d1ecf3111a6c0030a1fcd84a539c2))


### Docs

* split the reference and explain the upgrade ([8df3e67](https://github.com/Excoriate/tftest/commit/8df3e673b86eff4e5e4468447d725fb9d40475c9))

## [0.1.1](https://github.com/Excoriate/tftest/compare/v0.1.0...v0.1.1) (2026-12-23)


### Features

* **cli:** install the bundled TFTest skill for coding agents ([354d6da](https://github.com/Excoriate/tftest/commit/354d6da117b6755fe6483e4d3105d01bc093a27d))


### Other

* guide CLI agents and refresh contributor tooling ([6808850](https://github.com/Excoriate/tftest/commit/68088503f439c1950360024377c373173fe84ba9))
* guide CLI agents and refresh contributor tooling ([c648bcc](https://github.com/Excoriate/tftest/commit/c648bcc781e6f1663b38453e5ee8448e8562235f))


### Docs

* link the official handbook and show live release, CI and Go badges ([3b6a217](https://github.com/Excoriate/tftest/commit/3b6a217dbcad143ca2113c262d0818d27fe9a6bc))
* link the official handbook and show live release, CI and Go badges ([bf091a8](https://github.com/Excoriate/tftest/commit/bf091a86b2b77023ce0ce3d1893d41726e1f2ff1))
* name the handbook search dialog for assistive technology ([2fc23ee](https://github.com/Excoriate/tftest/commit/2fc23ee0fcd327499fcefd5d12142e17c2916b9f))
* publish the Terraform testing handbook on GitHub Pages ([a917200](https://github.com/Excoriate/tftest/commit/a9172004ae619f519875e27c7525489230ba3fcf))
* publish the Terraform testing handbook on GitHub Pages ([0f47a12](https://github.com/Excoriate/tftest/commit/0f47a127969453097d88b271be9fe5ed877ada0d))

## [0.1.0](https://github.com/Excoriate/tftest/compare/v0.0.17...v0.1.0) (2026-12-23)


### ⚠ BREAKING CHANGES

* explicit *terraform.Options callers, interface implementations and helpers must use github.com/gruntwork-io/terratest/modules/terraform/v2. TFTest keeps its own import path.

### Features

* migrate public Terraform options and stage methods to Terratest v2 ([a429106](https://github.com/Excoriate/tftest/commit/a4291064fc8775daf6fea724fa3af0dc5b62aacb))
* run Terraform input checks or install the CLI with GitHub Actions ([516b0d0](https://github.com/Excoriate/tftest/commit/516b0d0326f0b141a6c0d524fcf6421128c0ad43))
* run Terraform input checks or install the CLI with GitHub Actions ([7bdb822](https://github.com/Excoriate/tftest/commit/7bdb82293bec073426de667f55e9d78874da3c80))
* test Terraform input contracts offline and run explicit plan or Go tests ([c993226](https://github.com/Excoriate/tftest/commit/c99322602aa8ad9fe3f86fca80db361b593e751c))
* test Terraform input contracts offline and run explicit plan or Go tests ([c184423](https://github.com/Excoriate/tftest/commit/c184423167e2cf4ba31aac3ed48ef37b8997a1d4)), refs [#44](https://github.com/Excoriate/tftest/issues/44)


### Bug Fixes

* copy parallel fixtures when the checkout has a hidden parent ([7f27b36](https://github.com/Excoriate/tftest/commit/7f27b36f7c37d092f412cc538a949006df401ae6))
* initialize option-based stages and pass environment overrides without logging inputs ([2bbae9b](https://github.com/Excoriate/tftest/commit/2bbae9beac1e40c4b9695d224f6b39fc53ffe719))
* isolate saved plans and enforce change and JSONPath assertions ([cc62f0a](https://github.com/Excoriate/tftest/commit/cc62f0adc2fbd06c467eaaf3a3e3922bd52b0e2c))
* keep structured action reports out of workflow logs ([5293461](https://github.com/Excoriate/tftest/commit/52934614687f95a849597193003c84197aeb0786))
* verify released Go and CLI examples and replace Task with Just ([fddea8a](https://github.com/Excoriate/tftest/commit/fddea8ac75701a3eb939432a2654d9abfd457b1a))
* verify released Go and CLI examples and replace Task with Just ([ace4d8f](https://github.com/Excoriate/tftest/commit/ace4d8fd7491a188a265b4f148bc62a6b61f7ca1))


### Docs

* introduce the TFTest mark, banner and feature guide ([08dd007](https://github.com/Excoriate/tftest/commit/08dd007452adcaa93c8e8144f3f3a78c3cdc804f))
* match the plan example and show how to try the v2 checkout ([f1e1f4c](https://github.com/Excoriate/tftest/commit/f1e1f4c4bf93542225cf02792aee8b72af5901ac))
* remove a stray filename from the Apache license heading ([91fe3cf](https://github.com/Excoriate/tftest/commit/91fe3cf151df305d64cad4e22b846c96a59a5228))
* show the released import and a runnable local Go consumer ([2c388b2](https://github.com/Excoriate/tftest/commit/2c388b2a36e24242275233e2df8ba25edaeeae4e))
* walk through Terraform input rules, test strength and execution limits ([27ac31e](https://github.com/Excoriate/tftest/commit/27ac31e3a5bc75a3ade488d660c0504d4748e582))

## [0.0.17](https://github.com/Excoriate/tftest/compare/v0.0.16...v0.0.17) (2024-05-31)


### Features

* Add validation function for Terragrunt modules ([#40](https://github.com/Excoriate/tftest/issues/40)) ([fbe6175](https://github.com/Excoriate/tftest/commit/fbe61756bd2eb5a20f709d22e785d61bfaf903ad))
* **validation:** Add function to check if a file is a valid HCL file ([#39](https://github.com/Excoriate/tftest/issues/39)) ([115b9ec](https://github.com/Excoriate/tftest/commit/115b9ec58037ea76f3ece58a4abf6fb246d1bab7))
* **validation:** Add functions to check for Terragrunt and .hcl file validity ([#42](https://github.com/Excoriate/tftest/issues/42)) ([2bafbaa](https://github.com/Excoriate/tftest/commit/2bafbaaf5033178c636fe6c4c462094d6caeff1a))


### Refactoring

* **stage:** Change assert to require in compareValues function ([#37](https://github.com/Excoriate/tftest/issues/37)) ([8e3832f](https://github.com/Excoriate/tftest/commit/8e3832f096c9c8400191ffe689bf628f4b1e0ef0))

## [0.0.16](https://github.com/Excoriate/tftest/compare/v0.0.15...v0.0.16) (2024-05-23)


### Refactoring

* Add ability to specify plan file path in options ([#35](https://github.com/Excoriate/tftest/issues/35)) ([cf3655d](https://github.com/Excoriate/tftest/commit/cf3655d008872973a719effbf0a5aceff129a1c3))

## [0.0.15](https://github.com/Excoriate/tftest/compare/v0.0.14...v0.0.15) (2024-05-23)


### Features

* Add WithEnvVars option to pass environment variables ([#33](https://github.com/Excoriate/tftest/issues/33)) ([fd75143](https://github.com/Excoriate/tftest/commit/fd75143886d441c9dd45659b322f9b928690f13c))
* **scenario:** update NewWithOptions function to use default retryable errors with Terraform options ([#31](https://github.com/Excoriate/tftest/issues/31)) ([32a2381](https://github.com/Excoriate/tftest/commit/32a23810a7ed9a3acfe06938cef6fb67a36a5d2d))


### Bug Fixes

* Fix PlanFilePath to use absolute path instead of relative path ([#34](https://github.com/Excoriate/tftest/issues/34)) ([9e91a96](https://github.com/Excoriate/tftest/commit/9e91a964c6b74ec2f437cc6a59be266a7858eda3))


### Refactoring

* **client:** Use constant for plan output file path in New constructor. ([#30](https://github.com/Excoriate/tftest/issues/30)) ([b7e90f7](https://github.com/Excoriate/tftest/commit/b7e90f78c8d18dcfa19540643f140f95fe7c26fa))

## [0.0.14](https://github.com/Excoriate/tftest/compare/v0.0.13...v0.0.14) (2024-04-28)


### Features

* **cloudprovider:** add support for new AWS services ([#25](https://github.com/Excoriate/tftest/issues/25)) ([f70dae1](https://github.com/Excoriate/tftest/commit/f70dae1b2ad10d56db8daecb8f394dfd2e424424))

## [0.0.13](https://github.com/Excoriate/tftest/compare/v0.0.12...v0.0.13) (2024-04-17)


### Refactoring

* enhance git repo validator function ([b791280](https://github.com/Excoriate/tftest/commit/b7912804beed53ff48c05cde9695b1b839f6a7da))
* expose APIs for finding git repo by different methods ([17e7960](https://github.com/Excoriate/tftest/commit/17e7960964a2e9c815674fde606cdbe2c560e2d9))

## [0.0.12](https://github.com/Excoriate/tftest/compare/v0.0.11...v0.0.12) (2024-04-16)


### Other

* adding S3 client aws cloud provider ([#22](https://github.com/Excoriate/tftest/issues/22)) ([36950d4](https://github.com/Excoriate/tftest/commit/36950d4f594bac5d80c51f312ad8db42b297cec1))

## [0.0.11](https://github.com/Excoriate/tftest/compare/v0.0.10...v0.0.11) (2024-04-16)


### Features

* add support for JSONPath testcases ([#18](https://github.com/Excoriate/tftest/issues/18)) ([cb46401](https://github.com/Excoriate/tftest/commit/cb46401affebe2dbfe2fe72d19e7c0650f9e7ca9))

## [0.0.10](https://github.com/Excoriate/tftest/compare/v0.0.9...v0.0.10) (2024-04-02)


### Features

* Add test for ProcessTemplFile function ([#15](https://github.com/Excoriate/tftest/issues/15)) ([064c951](https://github.com/Excoriate/tftest/commit/064c951ab491b8a5c845c231cb678aedcc6df394))

## [0.0.9](https://github.com/Excoriate/tftest/compare/v0.0.8...v0.0.9) (2024-04-01)


### Features

* Add function to check if a directory is a git repository ([#13](https://github.com/Excoriate/tftest/issues/13)) ([6ad6ec0](https://github.com/Excoriate/tftest/commit/6ad6ec0d8c40d7f86bc603dd2df3becd1babe8cb))

## [0.0.8](https://github.com/Excoriate/tftest/compare/v0.0.7...v0.0.8) (2024-03-28)


### Features

* Improve Terraform variables and paths handling ([#12](https://github.com/Excoriate/tftest/issues/12)) ([48b0537](https://github.com/Excoriate/tftest/commit/48b05375d5de08ca7382740fcf02366663657afb))
* **tfvars:** Add function to get .tfvars files from a directory ([#10](https://github.com/Excoriate/tftest/issues/10)) ([a01a7db](https://github.com/Excoriate/tftest/commit/a01a7db5e60a2e26a671ad2658bb04aad09eb323))


### Refactoring

* Refactor GetRelativePathFromGitRepo function signature and variable names ([#9](https://github.com/Excoriate/tftest/issues/9)) ([10bbfa5](https://github.com/Excoriate/tftest/commit/10bbfa54e9730870be9808fd512438d6b5a6d943))

## [0.0.7](https://github.com/Excoriate/tftest/compare/v0.0.6...v0.0.7) (2024-03-28)


### Features

* add support for absolute path in the setup terraform for parallelism ([#6](https://github.com/Excoriate/tftest/issues/6)) ([3cc6a3a](https://github.com/Excoriate/tftest/commit/3cc6a3ab2815c43593a3ba9edd97a0e377cfa2f5))


### Refactoring

* Update Terraform directory setup for parallelism ([#8](https://github.com/Excoriate/tftest/issues/8)) ([2d06eea](https://github.com/Excoriate/tftest/commit/2d06eea752b120d19063278ee6b3c623bbf3cbe3))

## [0.0.6](https://github.com/Excoriate/tftest/compare/v0.0.5...v0.0.6) (2024-03-18)


### Features

* add paralellism as a built-in function into the client creation ([7e83867](https://github.com/Excoriate/tftest/commit/7e83867bbe03ff8b6732c41c17f840fccec6c09e))

## [0.0.5](https://github.com/Excoriate/tftest/compare/v0.0.4...v0.0.5) (2024-03-18)


### Refactoring

* remove options creation on advanced options ([5cc9f6d](https://github.com/Excoriate/tftest/commit/5cc9f6da9b29417cf022e7df5c0a791bdfcd9bad))

## [0.0.4](https://github.com/Excoriate/tftest/compare/v0.0.3...v0.0.4) (2024-03-18)


### Other

* make golangci happy ([ce5d0bf](https://github.com/Excoriate/tftest/commit/ce5d0bfc88a6e04a007b7ba8d417efaf1cd4ae7b))
* remove structure saving during initialization ([43a79b9](https://github.com/Excoriate/tftest/commit/43a79b9365b0ccfc378c4589621e601ba1ddfea4))

## [0.0.3](https://github.com/Excoriate/tftest/compare/v0.0.2...v0.0.3) (2024-03-18)


### Other

* amend 404 link on readme.md ([ef42f17](https://github.com/Excoriate/tftest/commit/ef42f17e66e6207e46679e5be8cb3fc78e47fd4b))


### Refactoring

* avoid naming collision on packages ([e930ccf](https://github.com/Excoriate/tftest/commit/e930ccf0d0ecf642e9a578f5bca2649d9ff904cf))

## [0.0.2](https://github.com/Excoriate/tftest/compare/v0.0.1...v0.0.2) (2024-03-18)


### Features

* add stages ([10995d4](https://github.com/Excoriate/tftest/commit/10995d43bd8e06fc38cc28f0d0905736c1aeec85))
* add stages apis ([a105513](https://github.com/Excoriate/tftest/commit/a10551313cff7532c8f4959dab083c7bef8ffe6b))
* first structural commit ([1f2de4a](https://github.com/Excoriate/tftest/commit/1f2de4ad92ba4ff86d363b2f3234d481dddb7c42))
* first structural commit ([e1f2dc7](https://github.com/Excoriate/tftest/commit/e1f2dc7673c81ca9884c3743872975729bc773ed))


### Bug Fixes

* remove unused test ([54b9551](https://github.com/Excoriate/tftest/commit/54b95516f9b065c8acab100108fac3a65f4d2a64))


### Docs

* add docs ([23ecb66](https://github.com/Excoriate/tftest/commit/23ecb66955007179a6bf37c37dc6c2f9df73cec8))
