# Coding Guidelines

- Do not add comments to code. Preserve existing comments.
- Prioritize readability. Use simple, direct constructs and avoid unnecessary complexity.
- Arrange functions so the file reads from top to bottom. Put the entry point first, then the helpers in the order the reader encounters them.
- Make each call clear on its own. Use names that show what an operation does and named variants when a boolean would hide the choice.
- Avoid high cyclomatic complexity and nested loops. Move complex logic into related functions and modules.
- Keep functions short. Extract a helper when its name explains a whole step. Keep related lines together when that makes the code easier to follow.
- Leave a blank line between all distinct code elements, including declarations, definitions, and logical blocks.
- Write code and user-facing text in the application in English.

## Git and GitHub

- Use short, descriptive branch names without prefixes such as `feat/`. For example, use `basic-prototype`.
- Write short, lowercase commit subjects without prefixes such as `feat:`. For example, use `make a basic prototype`.
- Omit the project name when the repository already makes it clear. Mention it when it improves clarity.
- Start top-level headings in pull request and issue descriptions at `###`. Use `####` for subsections and add one `#` for each deeper level. If the description needs only one heading, omit it and write the text directly.
- Omit routine verification from pull request and issue descriptions. Skip separate verification sections, lists of test, build, and lint commands you ran, and routine pass results. Mention failed or pending checks when they affect review or rollout.
- Ask before force-pushing.
