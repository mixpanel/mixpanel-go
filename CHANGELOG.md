# Changelog

## [v2.4.1](https://github.com/mixpanel/mixpanel-go/tree/v2.4.1) (2026-12-09)

### Fixes
- Debug HTTP output cleanup ([#118](https://github.com/mixpanel/mixpanel-go/pull/118))

### Chores
- verify version constant matches tag on publish ([#117](https://github.com/mixpanel/mixpanel-go/pull/117))

[Full Changelog](https://github.com/mixpanel/mixpanel-go/compare/v2.4.0...v2.4.1)

## [v2.4.0](https://github.com/mixpanel/mixpanel-go/tree/v2.4.0) (2026-12-02)

### Features
- hierarchical groups support ([#107](https://github.com/mixpanel/mixpanel-go/pull/107))

### Fixes
- report the released version as $lib_version ([#115](https://github.com/mixpanel/mixpanel-go/pull/115))

[Full Changelog](https://github.com/mixpanel/mixpanel-go/compare/v2.3.0...v2.4.0)

## [v2.3.0](https://github.com/mixpanel/mixpanel-go/tree/v2.3.0) (2026-11-23)

### Features
- tag OpenFeature exposures with $openfeature_provider (SDK-448) ([#108](https://github.com/mixpanel/mixpanel-go/pull/108))

[Full Changelog](https://github.com/mixpanel/mixpanel-go/compare/v2.2.0...v2.3.0)

## [v2.2.0](https://github.com/mixpanel/mixpanel-go/tree/v2.2.0) (2026-09-01)

### Features
- Implement semver and date custom ops for flags runtime props ([#105](https://github.com/mixpanel/mixpanel-go/pull/105))

[Full Changelog](https://github.com/mixpanel/mixpanel-go/compare/v2.1.0...v2.2.0)

## [v2.1.0](https://github.com/mixpanel/mixpanel-go/tree/v2.1.0) (2026-07-24)

### Features
- add VariantSource + FallbackReason fields (SDK-79) ([#98](https://github.com/mixpanel/mixpanel-go/pull/98))

### Fixes
- allow capability to offload reportExposure to async thread (SDK-80) ([#99](https://github.com/mixpanel/mixpanel-go/pull/99))
- coerce nested int64s in ObjectEvaluation result ([#100](https://github.com/mixpanel/mixpanel-go/pull/100))

[Full Changelog](https://github.com/mixpanel/mixpanel-go/compare/v2.0.0...v2.1.0)

## [v2.0.0](https://github.com/mixpanel/mixpanel-go/tree/v2.0.0) (2026-05-13)

Initial entry. Future releases will be appended here automatically by the
`prepare-release` workflow.
