module.exports = {
  extends: ['@commitlint/config-conventional'],
  // release-please's release commit ends with the release App's Signed-off-by line, which is longer
  // than the 100-character footer limit; the commit is generated, so skip it rather than raise the limit.
  ignores: [(m) => /^chore\(main\): release \d+\.\d+\.\d+/.test(m)],
};
