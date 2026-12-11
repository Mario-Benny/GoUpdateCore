# GoUpdateCore v1.0.0 license migration report

## Change

- Publication folder: D:\Github仓库\GoUpdataCore.
- Previous project license: MIT. New project license and SPDX identifier: Zlib.
- Standard text checked against OSI https://opensource.org/license/zlib and SPDX https://spdx.org/licenses/Zlib.html. The LICENSE body follows the SPDX standard wording and its three conditions without added restrictions.
- Copyright line retained from the former LICENSE: Copyright (c) 2026 GoUpdateCore contributors.
- Modified: LICENSE, README.md, README.zh-CN.md, README.es.md, README_OPTIMIZATION_REPORT.md. Added this report.
- English README now says Zlib License and its static Shields.io badge says License-Zlib. Chinese says Zlib 许可证; Spanish says Licencia Zlib. All link to the root LICENSE. Existing structure and technical examples were retained.

## Inspection and checks

- Exact MIT term scan over the publication folder returned no matches after migration. The earlier README optimization report's current-license statements were updated; no third-party MIT declaration was changed.
- No project source header contained an SPDX-License-Identifier or separate copyright notice. No vendored third-party Go module or third-party license file was found. The user-supplied logo is a separate asset; its ownership/relicense status is not established by the source tree.
- No evidence in this folder establishes whether a previous MIT build was publicly distributed. If one was, its historical MIT grant remains in effect and must not be rewritten.
- README local links and images: all three versions have zero missing local targets. LICENSE remains UTF-8 and named LICENSE.
- Official EXE SHA-256 before and after: 2E48ED6D0F2086878A510DB03D65704B7D5EE45C654813B86F3D4ADB6C3305BC. No build or Go test was run.
- No .git directory exists; no Git or GitHub publication action was performed.

## Pending ownership question

The phrase GoUpdateCore contributors is the only existing copyright-holder identification found in the publication materials. It was preserved rather than replaced with an invented person or company. The actual copyright holders, authority to relicense contributions, and rights to the supplied logo still need confirmation from the project owner. This report makes no legal conclusion about those rights.

**NOT READY**

The files consistently use the standard Zlib license, but ownership and relicensing authority have not been independently established for release.
