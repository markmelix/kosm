## Verification

- Run heavyweight verification in GitHub Actions using the repository's existing
  checks. Push the branch, then inspect the results for the current PR head.
  Use CI for full test suites, repository-wide lint, integration and end-to-end
  tests, and checks that start containers or Kubernetes.
- Before opening or updating a PR, run quick local checks that are likely
  to catch review feedback, such as `git diff --check`, Go formatting, or
  linting and short unit tests for the changed packages. Local use of a
  repository-wide lint or formatting command is fine when its toolchain is
  already available and the command runs quickly. Leave slow checks, tooling
  setup, and dependency downloads for verification to CI.

## Coding Guidelines

- Preserve existing comments. Describe each Go package in one brief package
  comment above the `package` declaration in its main source file. Use the main
  test file for an external test package. Keep other comments out of new code.
- Prioritize readability. Use simple, direct constructs and avoid unnecessary complexity.
- Arrange functions so the file reads from top to bottom. Put the entry point first, then the helpers in the order the reader encounters them.
- Make each call clear on its own. Use names that show what an operation does and named variants when a boolean would hide the choice.
- Avoid high cyclomatic complexity and nested loops. Move complex logic into related functions and modules.
- Keep entry points focused on orchestration. Extract each named step into a
  helper, including short steps that make a workflow easier to follow. Keep
  helpers near the first caller and order them by when the caller uses them.
- Leave a blank line between all distinct code elements, including declarations, definitions, and logical blocks.
- Write code and user-facing text in the application in English.

### Pre-1.0 development

- Until Kosm reaches v1.0.0, prioritize rapid development. Breaking changes
  are acceptable. Compatibility layers and migrations are optional unless
  the task explicitly requires them.

### Go

- Verify the Go lint and formatting checks in CI on the current PR head.
  Moved or edited lines can expose lint violations already present in the code.
- Define fixed errors at package scope and start error messages with a lowercase
  letter. Wrap errors with `fmt.Errorf` and `%w` when adding details or returning
  an error from another package.
- Separate a final return from the preceding statements with a blank line.
- Assign an error before checking it. Check cleanup errors or explicitly
  discard them when they have no effect on the result, as with closing the
  body of an HTTP response used only for its status code.
- Populate all fields in struct literals, including intentional zero values,
  or start from a zero-value struct and assign the fields you need.
- Give timeouts and polling intervals named constants. Write CLI output with
  `fmt.Fprint`, `fmt.Fprintf`, or `fmt.Fprintln` to an explicit stream. Handle
  write errors or explicitly discard them for best-effort output.
- Use `json:",omitzero"` for optional value-typed structs. For HTTP payloads and
  Kubernetes patches, verify the serialized forms of absent fields, explicit
  zero values, and nulls when changing struct types or JSON tags.
- Keep Kubernetes writes typed at the API boundary. Test the JSON shape for
  server-side apply and merge patch when changing what they send.
- Apply Go layout and error conventions to production code and tests.

### Markdown

- In Markdown files, start top-level headings at `##`. Use `###` for
  subsections and add one `#` for each deeper level, up to `######`.

- Edit a README only when the user explicitly asks for a specific addition,
  correction, or removal in that README. Without that instruction, leave README
  files untouched during code changes, refactors, formatting, and edits to
  other files.
- Edit historical specifications in `specs/` only when the user explicitly
  asks to change them. You may update the new specification that governs the
  current task as part of that work.

### Ignore files

- Keep ignore files such as `.gitignore`, `.dockerignore`, and `.prettierignore`
  free of blank lines.

### Git and GitHub

- Make every repository change through a pull request. Create a branch before
  editing, then push it and open a PR as soon as the changes are ready to
  share. Describe the change in the PR and link the relevant issue when one
  exists. Leave the PR open for review unless the user has asked you to merge it.
- Use short, descriptive branch names without prefixes such as `feat/`. For example, use `basic-prototype`.
- Start every commit subject with an imperative verb in its base form. For
  example, begin with `add`, `fix`, or `make`. Keep the entire subject
  lowercase and skip prefixes such as `feat:`. Use at most 50 characters,
  including the space and `(#<number>)` suffix when present.
- Describe one main action in each subject. If a PR contains several changes,
  pick its primary change for the squash subject and cover secondary changes
  in the PR description. For example, summarize a pilot specification and
  incidental merge rules as `document the socrat pilot (#7)`.
- Omit the project name when the repository already makes it clear. Mention it when it improves clarity.
- Capitalize the first letter of every pull request and issue title. For
  example, use `Add remote deployment` for a pull request and
  `Support custom domains` for an issue.
- Start top-level headings in pull request and issue descriptions at `###`. Use `####` for subsections and add one `#` for each deeper level. If the description needs only one heading, omit it and write the text directly.
- Omit routine verification from pull request and issue descriptions. Skip separate verification sections, lists of test, build, and lint commands you ran, and routine pass results. Mention failed or pending checks when they affect review or rollout.
- When authorized to merge a pull request into `main`, use **Squash and merge**.
  Set the squash commit subject to a short, lowercase imperative that describes
  the change, followed by the PR number in GitHub's `(#<number>)` format.
  For example, use `add authenticated remote deployment (#5)`. Follow the
  existing `main` history for the style.
- Clear the squash commit body completely. In the GitHub merge dialog, remove
  any prefilled description. In a CLI or API call, explicitly submit an empty
  body. Verify that the commit on `main` has the intended subject and an empty body.
- After confirming a pull request merged into `main`, switch to `main` and
  delete the merged PR's source branch both locally and on `origin`. Verify
  the branch still points to the merged PR head before deleting it. If it
  has new commits, keep it and report the divergence.
- Ask before force-pushing.

### Updating agent instructions

- Write each rule in `AGENTS.md` so an agent reading it for the first time can
  apply it without prior conversations. Name the scope, the action to take,
  and any required format or exception. Include a short example when it
  clarifies the rule.
