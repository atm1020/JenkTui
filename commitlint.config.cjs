const firstLine = (commit) => commit.trimStart().split(/\r?\n/, 1)[0].trim();

module.exports = {
  // Deliberate bypasses (reviewed and accepted in PR #54):
  // - Merge commits: first lines starting with "Merge " (covers custom merge
  //   subjects like "Merge ATM-57 follow-up: ...").
  // - Ticket-suffixed commits: the E2E feature history uses descriptive
  //   non-conventional subjects ending in "(ATM-<n>)" (e.g. "dev/e2e: ... (ATM-61)").
  // Scope: these ignores disable ALL commitlint rules (including type-enum,
  // type-empty, and scope-case) for matching first lines. Only the first line
  // is inspected, so bodies mentioning "(ATM-<n>)" still get linted.
  // New commits should still use Conventional Commit types (see CONTRIBUTING.md).
  ignores: [
    (commit) => firstLine(commit).startsWith("Merge "),
    (commit) => /\(ATM-\d+\)$/.test(firstLine(commit)),
  ],
  rules: {
    "type-case": [2, "always", "lower-case"],
    "type-empty": [2, "never"],
    "type-enum": [
      2,
      "always",
      [
        "build",
        "chore",
        "ci",
        "docs",
        "feat",
        "fix",
        "perf",
        "refactor",
        "revert",
        "style",
        "test"
      ]
    ],
    "scope-case": [2, "always", "kebab-case"],
    "subject-case": [0],
    "subject-empty": [2, "never"]
  }
}
