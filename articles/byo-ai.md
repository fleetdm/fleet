# Bring your own (BYO) AI

By default, Fleet's [AI profile builder](https://fleetdm.com/guides/custom-os-settings) uses Fleet's [built-in AI](https://fleetdm.com/guides/ai-in-fleet). If your organization requires an approved AI provider, you can connect a custom AI provider, Anthropic or OpenAI, instead. The same provider is used for [policy autofill](https://fleetdm.com/guides/fleet-ai-assisted-policy-descriptions-and-resolutions).

When a custom AI provider is configured, Fleet only uses that provider. If the provider is unavailable, profile generation fails with an error. Fleet doesn't fall back to its built-in AI.

## Get an API key

Fleet connects to your provider with an API key, the same way it connects to other third-party services. Both Anthropic and OpenAI show the full key only once, when it's created. If you didn't save an existing key, create a new one.

We recommend creating a dedicated key for Fleet, so you can track its usage and revoke it without affecting other tools.

### Anthropic

1. Sign in to the [Claude Console](https://platform.claude.com/).

2. Go to the [API keys](https://platform.claude.com/settings/keys) page.

3. Select **Create key** and name the key (for example, "Fleet").

4. Set **Expiration** to **Never**, so profile generation doesn't stop working when the key expires.

5. Set **Linked account** to a service account.

6. Scope the key to **Default workspace**.

7. Copy the key, which starts with `sk-ant-`, and store it somewhere safe, like a secrets manager.

Use a service account key instead of a personal key. Personal keys stop working if the person who created them leaves your organization.

If **Create key** is disabled, your role might not allow you to create keys. Ask an organization admin in the Claude Console to create a service account key for you.

### OpenAI

1. Sign in to the [OpenAI Platform](https://platform.openai.com/).

2. Go to the [API keys](https://platform.openai.com/api-keys) page.

3. Select **Create new secret key**.

4. Set **Owned by** to **Service account**.

5. Enter a **Service Key Name** (for example, "Fleet").

6. Set **Project** to **Default project**.

7. Set **Expiration** to **Never**, so profile generation doesn't stop working when the key expires.

8. Select **Create secret key**.

9. Copy the key and store it somewhere safe, like a secrets manager.

Use a service account key instead of a user key. User keys are tied to a person and must be revoked when they leave your organization.

Service account keys have full access to their project. To limit what the key can access, create a separate project for Fleet and select it in step 6.

Creating service account keys requires the organization owner or project owner role. If you don't see the option, ask an owner to create the key for you.

If your account doesn't have billing set up, OpenAI might not let you create or use a key. Check **Billing** in the OpenAI Platform.

## Connect a custom AI provider

1. In Fleet, go to **Organization settings** > **AI and MCP**.

2. Select your provider: **Anthropic** or **OpenAI**.

3. Enter your API key.

4. Enter a model ID for each task level, like claude-opus-5-5. Use the **model ID**, not the model’s display name. Find current model IDs on the [Anthropic models page](https://platform.claude.com/docs/en/models/overview) or the [OpenAI models page](https://developers.openai.com/api/docs/models).

5. Select **Save**.

> OpenAI’s models page also lists image, video, and audio models, and models meant for ChatGPT. These won’t work with Fleet. Use a text model, such as a GPT-6 model.

Fleet checks your model IDs when you save. If a model isn't found, the field is shown in red with an error.

After you save, the API key is hidden. To change it, enter a new key.

## Models

Fleet uses a different model depending on how complex the request is:

- **Low**: configuration profile names and descriptions, lookups during configuration profile generation, and policy autofill. Support for Android profiles is [coming soon](https://github.com/fleetdm/fleet/issues/54801).
- **High**: Windows and macOS profile generation.

Fleet sends the matching effort level to your provider with each request. Models that don't support effort are used without it. These models support effort:

- **Anthropic**: Most current models. See [Anthropic's effort docs](https://platform.claude.com/docs/en/build-with-claude/effort) for supported models.
- **OpenAI**: Reasoning models. See [OpenAI's reasoning guide](https://developers.openai.com/api/docs/guides/reasoning) for supported models.

## GitOps

To configure your provider in GitOps, use the [`ai_provider`](https://fleetdm.com/docs/configuration/yaml-files#ai-provider) section in your `default.yml`. Store your API key as an environment variable, not in plain text.

## Switch back to Fleet's built-in AI

To stop using your custom AI provider, go to **Organization settings** > **AI and MCP** and select **Fleet's native AI** under **AI models**. Fleet uses its built-in AI for all new requests.

## Troubleshooting

If profile generation fails, Fleet shows an error explaining why:

- **API key isn't valid**: The key was revoked, expired, or entered incorrectly. Create a new key and update it in Fleet.
- **No available credits**: Add credits or update billing in your provider's console.
- **Model wasn't found**: The provider may have retired the model. Update the model ID in Fleet.
- **Couldn't connect** or **rate limiting requests**: The provider is temporarily unavailable. Try again later.

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="melpike">
<meta name="authorFullName" value="Mel Pike">
<meta name="publishedOn" value="2026-11-11">
<meta name="articleTitle" value="Use your own AI provider">
<meta name="description" value="Learn how to connect a custom AI provider, Anthropic or OpenAI, to Fleet's AI profile builder.">
