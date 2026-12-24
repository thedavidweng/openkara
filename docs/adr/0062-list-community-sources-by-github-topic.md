# ADR 0062 — List community sources by GitHub topic

Date: 2026-12-24
Status: accepted

## Context

ADR 0061 lets an author share a source as `owner/name`. A listener still has to
hear about the repository somewhere else. A list that the project maintains
would need a review for each entry, and would look like an endorsement.

## Decision

Discover lists the GitHub repositories with the topic `openkara-source`, below
the packages from the added registries. The host asks the search API of GitHub
when Discover opens for the first time in a settings window. The query leaves
out archived repositories and templates, so the source template does not appear.

A listed repository is only an address. Adding it asks the same question as
typing it, and installing its source is a separate step. The page says that
OpenKara has not reviewed the repositories.

## Consequences

- An author lists a source by adding the topic. Nobody maintains a list.
- OpenKara cannot remove a bad entry. GitHub handles reports.
- The search shows the 50 repositories with the most stars. A repository without
  a release appears too, and adding it reports the missing registry.
- Opening Discover contacts `api.github.com`. Without a sign-in, GitHub allows
  ten searches a minute for one address.
