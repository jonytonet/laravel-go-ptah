# Changelog

All notable changes to `laravel-go-ptah` (ptah for Laravel for Go) are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html). In 0.x, a minor release may change the Go
API; a patch release only fixes.

## [Unreleased]

## [0.1.2] - 2026-12-28

### Fixed

- **`ptah:install` and `ptah:forge` beside another package.** With `Packages: []laravel.Package{other.Package()}`
  on one line, the command stopped with "bootstrap/app.go cannot be formatted". `ptah:field` had the same
  defect with a one-line `validation.For`.

## [0.1.1] - 2026-12-28

### Changed

- **Fewer queries per request.** The config of a screen is read once per request, and the menu reads
  the configs of its screens at once.

## [0.1.0] - 2026-12-27

First release, for Laravel for Go 0.7 and PostgreSQL. It has the features of ptah for PHP 1.71 and of
`laravel-rust-ptah` 0.3.2, with the same HTTP contract, the same screen config, and the same pages of
`@ptah-ui/kit`.

### Added

- **Screens**: listing, form, trash, bulk and row actions, saved filters and preferences, totals and
  group breaks, kanban, calendar, master and detail, history, attachments, drafts, import, and export
  to Excel, PDF, and print, in the request or in a queue.
- **Login**: password reset, two-factor codes, recovery codes, sessions, profile, and appearance.
- **Modules**: menu, companies, roles and permissions with an audit, notifications, settings, and an
  AI assistant with tools that ask before they write.
- **Config**: the visual editor, `ptah:config` and its wizard, export, import, and a doctor.
- **Generators**: `ptah:install` for React and Vue, `ptah:forge`, `ptah:field`, and `ptah:blueprint`.
- **Developer tools**: `ptah:map`, `ptah:screen`, `ptah:check`, `ptah:why-empty`, `ptah:last-error`,
  `ptah:upgrade-check`, `ptah:docs`, an MCP server, skills for coding agents, and a JSON Schema.
