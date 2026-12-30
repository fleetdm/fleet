# Migrating to GitOps using `fleetctl`

## Introduction

At Fleet, we are strong proponents of using [GitOps](https://fleetdm.com/guides/sysadmin-diaries-gitops-a-strategic-advantage#basic-article) to manage your configuration, as it [improves reliability, reduces errors, and enables consistent, auditable management of your device infrastructure](https://fleetdm.com/guides/preventing-mistakes-with-gitops). But what if you already have a Fleet instance with complex configuration or a large numbers of labels, policies, reports, or software installers? How can you migrate your configuration management to GitOps while ensuring that nothing is lost in the shuffle?

Enter `fleetctl generate-gitops`.

## What is `generate-gitops`?

The `generate-gitops` command is a migration tool that takes your existing Fleet configuration and transforms it into a series of GitOps-ready files. The format and layout of the files reflects our best-practice recommendations for using GitOps.

## Basic usage

> First ensure that [you have fleetctl installed](https://fleetdm.com/guides/fleetctl) and have logged in via `fleetctl login`.

To generate a new set of GitOps files reflecting your current configuration, open a terminal and run:

`fleetctl generate-gitops --dir /path/to/your/desired/gitops/folder`

If the specified folder already exists, it must be empty, or else the command will exit for safety. If you are sure you'd like to generate your GitOps files in a non-empty folder, you may use the `--force` option:

`fleetctl generate-gitops --dir /path/to/your/desired/gitops/folder --force`

The `--force` option may come in handy if you've already initialized a Git repo in the chosen folder.

If a script or Apple declaration (DDM) asset name contains `/` or `\`, `generate-gitops` replaces those characters with `-` in the exported file name instead of creating nested folders. New scripts and assets can't have these characters in their names.

## Handling sensitive information

It is generally not recommended to store sensitive information such as Fleet enrollment secrets directly in a version control framework like Git, even when using a private repository on a provider like GitLab or GitHub. By default, the `generate-gitops` command will leave comments in place of sensitive items, and display a list of filenames and keys that will need to be updated manually before the files are ready to be used with GitOps. A typical strategy for dealing with these items is to store their contents in environment variables or "secrets" on a version control provider, and then refer to the variable within your GitOps file. For example:

```yaml
- secrets:
    - secret: $ENROLLMENT_SECRET
```

To include some of these items in plaintext, use the `--insecure` option. It adds enroll secrets, certificate authority secrets (except EJBCA), SSO metadata, and end user authentication metadata. The Fleet API never returns some secrets, such as the SMTP password and integration API tokens. For these, `generate-gitops` always leaves comments and lists them at the end, so you still add them by hand. Don't commit files generated with `--insecure` to version control.

If enroll secrets, labels, or software are excepted from GitOps management (**Settings** > **Integrations** > **Change management**), the generated files leave out those keys, even with `--insecure`, because `fleetctl gitops` rejects them. The command lists each key it left out at the end.

## Other options

The `generate-gitops` tool includes a few other options to make migrating to GitOps easier:

- `--print` : Print the configuration to `stdout` rather than to files.
- `--fleet` : **Available in Fleet Premium.** Only output the configuration files of the fleet with the specified name. Output the global configuration with `--fleet global`, or Unassigned with `--fleet unassigned`.
- `--key` : Display the value of a specific, dot-delimited key, e.g. `agent_options.config.decorators`. Searches for the given key in the global configuration by default; use in conjunction with `--fleet` to output config from a specific fleet.

See `fleetctl generate-gitops --help` for all options.

## Known issues

- The migration tool does not output YARA rules at this time. If you have previously used GitOps to apply YARA rules, you will need to manually add them to any output from the tool to ensure that your existing rules are maintained.
- The migration tool does not output the `setup_experience` key configuration at this time. If you have customized configuration for hosts during enrollment such as installing a bootstrap package or software, or running a script, the tool will output a placeholder for you to replace with the correct details. See [the GitOps reference](https://fleetdm.com/docs/configuration/yaml-files#setup-experience) for more information on `setup_experience`.

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="sgress454">
<meta name="authorFullName" value="Scott Gress">
<meta name="publishedOn" value="2025-05-22">
<meta name="articleTitle" value="Migrating to GitOps using fleetctl">
<meta name="description" value="Instructions for migrating your Fleet configuration to GitOps.">
