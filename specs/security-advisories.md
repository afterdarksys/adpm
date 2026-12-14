# Installed-package security advisories

```sh
adpm security                         # Affected installed entries (default)
adpm security --show-all              # Includes unknown coverage and no known matches
adpm security --show-affected --json
adpm security --show-exploited        # Affected advisory CVEs present in CISA KEV
adpm security --native --show-all     # Add supported native Linux inventory
adpm security --root ./vm-root --native --json
adpm security --offline --show-all
adpm security --refresh --fail-on-affected
```

ADPM queries OSV for exact upstream ecosystem/name/version identities or versioned
package URLs. Native Arch packages use the Arch security tracker and native
`vercmp`, not ADPM semantic-version comparisons. CVE IDs and aliases from affected
advisories are cross-referenced with CISA's Known Exploited Vulnerabilities catalog.
This is read-only reporting: it does not install updates or execute target-root
package scripts. Native queries use host package tools against the requested root.

Installed package identities are sent to the relevant advisory service during
online queries. HTTPS verification is required; redirects outside the source
origin are refused. Responses, pagination, request duration, and concurrency are
bounded. Reports include source fetch times. Results are cached by exact request
under `DATABASE/security-cache`, for 24 hours by default (`--max-age`).
`--refresh` forces online refresh; failed refreshes do not silently use cached data.
`--offline` requires sufficiently fresh cached responses for the current inventory.
Errors produce an incomplete report and nonzero exit status. Cache age measures
fetch age, not the publisher's age or completeness of the underlying advisories.

The report distinguishes `affected`, `no-known-advisories`, and `unknown`.
No known matches is not proof of safety. Unknown identities, unsupported mappings,
and source failures are visible. Display filters do not change full-inventory
coverage counts or `--fail-on-affected` decisions. `--show-*` filters are mutually
exclusive. JSON retains advisory links, aliases, errors, and threat source evidence.

## Package identity and coverage

New installations retain advisory and SBOM metadata in the installed ledger.
Publish an exact upstream identity when building:

```sh
adpm build --name bundled-tool --version 1.0 --payload ./rootfs --no-hooks \
  --advisory-ecosystem PyPI --advisory-name upstream-tool --advisory-version 2.3.4
# Alternatively:
adpm build --name tool --version 1 --payload ./rootfs --no-hooks \
  --advisory-purl 'pkg:pypi/upstream-tool@2.3.4'
```

Ecosystem names are case-sensitive and must include distribution release/product
scope when required. An ADPM packaging version is not necessarily the upstream
component version. Publishers are responsible for accurate identities and for
separately identifying bundled components. This metadata is covered by package
signatures when the archive is signed.

Generated Python-wheel SBOM entries now include the normalized project name and
wheel version. Generic native-library filenames remain unknown; ADPM does not
invent upstream versions from filenames. Older installed records without advisory
or SBOM metadata require reinstalling an updated package for this coverage.
Converted Arch identity is taken from retained native metadata, including the
original epoch/pkgrel, rather than a mapped ADPM version.

`--native` currently supports:

- Debian and Ubuntu: binary inventory mapped to exact source package versions and
  release-scoped OSV ecosystems. Ubuntu LTS is read from os-release. Ubuntu Pro/ESM
  subscription-specific mappings are not inferred.
- Rocky Linux and AlmaLinux: conservative mapping where source RPM name/version/
  release match the binary identity. Split packages with uncertain source identity
  are shown as unknown.
- RHEL, Fedora, and CentOS: inventory is shown as unknown until product-stream
  mappings are supplied by a future adapter; distro names alone are insufficient.
- Arch: native inventory and tracker entries, with exact affected/fixed versions
  compared using `vercmp`. The tracker may not establish an earlier affected
  boundary; uncertain ranges remain incomplete rather than being guessed safe.

ADPM advisory identities and bundled-component queries work on Linux and macOS.
Native macOS/Windows package inventories and comprehensive vendor feeds are not
implemented in this milestone. Existing native RPM/pacman snapshot files are not
mistaken for a fresh live inventory.

## Zero-days versus known exploitation

KEV means known exploitation, not necessarily zero-day exploitation. Absence from
KEV does not mean a vulnerability is unexploited. ADPM never infers zero-day status
from CVSS, advisory age, missing fixes, or KEV membership.

For a source-confirmed zero-day view, supply an organization-approved HTTPS feed:

```sh
adpm security --show-0day --zero-day-feed https://security.example.com/zero-days.json
```

The feed format is:

```json
{
  "version": 1,
  "confirmed_zero_days": [
    {"cve": "CVE-2025-12345", "source": "https://vendor.example.com/advisory"}
  ]
}
```

Each confirmation must identify a CVE and an HTTPS evidence URL. The configured
feed is an explicit trust input, authenticated by HTTPS; ADPM does not independently
adjudicate the publisher's claim. `confirmed_zero_day` means the source identifies
zero-day history, not that a fix remains unavailable today. Unknown classifications
remain null. `--show-0day` without a confirmation feed fails with an explanation.

## Upstream references

- [OSV query API](https://google.github.io/osv.dev/post-v1-query/)
- [OSV ecosystem identity rules](https://ossf.github.io/osv-schema/#affectedpackage-field)
- [CISA KEV schema](https://github.com/cisagov/kev-data/blob/develop/known_exploited_vulnerabilities_schema.json)
- [Arch security tracker](https://security.archlinux.org/)
