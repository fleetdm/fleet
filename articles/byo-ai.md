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

2. Under **AI models**, select **Custom**. **Generative AI** must be on. If it's off, **AI models** is disabled.

3. Select your provider: **Anthropic** or **OpenAI**.

4. Enter your API key.

5. Enter a model ID for each task level, like `claude-sonnet-5-5` for **High**. Use the **model ID**, not the model's display name. Find current model IDs on the [Anthropic models page](https://platform.claude.com/docs/en/models/overview) or the [OpenAI models page](https://developers.openai.com/api/docs/models).

6. Select **Save**.

> **Note:** OpenAI's models page also lists image, video, and audio models, and models meant for ChatGPT. These won't work with Fleet. Use a text model, such as a GPT-6 model.

When you save, Fleet checks your API key and model IDs without spending tokens. It also rejects common OpenAI models that can't generate text, such as embedding models. If a model isn't found or isn't a text model, Fleet shows an error that names the model.

Saving doesn't check whether your account has credits. For a restricted OpenAI key, it also doesn't check whether the key can generate text. A restricted OpenAI key needs permission to list models and to generate.

After you save, the API key is hidden. To change it, enter a new key.

If you switch providers, Fleet clears the API key and model IDs. Enter a key and models for the new provider.

If Fleet's check fails, nothing on the page is saved.

Global admins and GitOps users can change the AI provider.

> **Note:** Admins, maintainers, and GitOps users (global or on any fleet) can generate profiles and autofill policies, so they all use your organization's key. Their prompts and policy SQL go to your provider.

## Models

Fleet uses a different model depending on how complex the request is:

- **Low**: configuration profile names and descriptions, schema lookups during configuration profile generation, and policy autofill.
- **High**: Windows and macOS profile generation.

We recommend these models:

| Provider | Low | High |
|---|---|---|
| Anthropic | `claude-haiku-5-5` | `claude-sonnet-5-5` |
| OpenAI | `gpt-6-luna` | `gpt-6.2-sol` |

Fleet sends low effort to your provider for both models.

For OpenAI, Fleet uses [Fast mode](https://developers.openai.com/api/docs/guides/fast-mode) to keep generation under about 10 seconds, which is how long Fleet waits for a profile. OpenAI charges more per token for Fast mode than for standard processing. See [OpenAI's pricing](https://openai.com/api-fast-mode/) for rates. Models that don't support Fast mode use standard processing.

If generation takes longer than about 10 seconds, Fleet shows a timeout error, and you can create the profile manually instead. A "think harder" mode that sends higher effort is [coming soon](https://github.com/fleetdm/fleet/issues/61948).

> **Note:** For some Claude models, Anthropic may re-run a declined request on another model it chooses. That request is billed to your key.

## Pricing and spending limits

Bring your own AI is available on Fleet Free. When you use your own provider, Fleet doesn't apply a monthly limit to AI requests. To control costs, set spending limits with your provider.

## Proxies

Fleet sends provider requests through the proxy set in `HTTPS_PROXY`. If the proxy is on a private network address, set [`server_allow_private_network_integrations`](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-allow-private-network-integrations) to `true`. A proxy on a loopback address, like `127.0.0.1`, doesn't work.

## GitOps

To configure your provider in GitOps, use the [`ai_provider`](https://fleetdm.com/docs/configuration/yaml-files#ai-provider) section in your `default.yml`. Store your API key as an environment variable, not in plain text.

When the provider, API key, or a model changes, `fleetctl gitops` checks them with the provider, including with `--dry-run`.

If you remove `ai_provider` from `default.yml`, Fleet switches back to its built-in AI and clears the API key and model IDs. If GitOps mode is on, the **AI models** settings in the UI can't be edited.

## Switch back to Fleet's built-in AI

1. Go to **Organization settings** > **AI and MCP**.

2. Under **AI models**, select **Fleet's native AI**.

3. Select **Save**.

Fleet clears the API key and model IDs and uses its built-in AI for all new requests.

## Troubleshooting

If saving, profile generation, or policy autofill fails, Fleet shows an error explaining why:

- **API key isn't valid**: The key was revoked, expired, or entered incorrectly. Create a new key and update it in Fleet. Fleet encrypts the key with the Fleet server's private key, so if the [private key](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key) changes, the key stops working. Enter the key again. During generation, a restricted OpenAI key that's missing a permission also shows this error.
- **API key doesn't have access or is restricted** (when saving): The key can't list models or generate text. For a restricted OpenAI key, allow both in the OpenAI Platform.
- **No available credits** (during generation): Add credits or update billing in your provider's console.
- **Model not found** or **The model wasn't found**: The provider may have retired the model. Update the model ID in Fleet.
- **Not a text model** (when saving): Choose a text model. See the note in [Connect a custom AI provider](#connect-a-custom-ai-provider).
- **The AI service timed out** (during generation): The provider took longer than Fleet waits. Try again, or create the profile manually.
- **Couldn't connect** or **rate limiting requests**: The provider is temporarily unavailable. Try again later. If Fleet connects through a proxy, see [Proxies](#proxies).

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="melpike">
<meta name="authorFullName" value="Mel Pike">
<meta name="publishedOn" value="2026-11-11">
<meta name="articleTitle" value="Use your own AI provider">
<meta name="description" value="Learn how to connect a custom AI provider, Anthropic or OpenAI, to Fleet's AI profile builder.">
