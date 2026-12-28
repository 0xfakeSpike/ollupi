---
name: packaging-notarization
short_description: 签名、打包和公证 macOS 应用
description: Prepare and verify macOS app signing, packaging and notarization.
---

Confirm target architecture, bundle identifier, version, signing identity and requested distribution channel. Inspect nested executables, entitlements and the project's release procedure. Keep secrets in configured credential stores. Never replace missing release credentials with an undisclosed ad hoc signature.

Verify signatures and packaged contents after building. Submit for notarization only when authorized. Track the request ID and check its status before retrying. For an accepted submission verify stapling where supported and test the distributed artifact on a clean path. Report signing, notarization, installation and publication as separate results.
