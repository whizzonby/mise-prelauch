# Turning on AI in production

AI powers Ask Mise AI, briefing narratives and (Sprint 10.1) the advisory recipe review and recipe observations. Everything else
works without it. The key is never stored in the database; it lives only in the server's environment file.

## 1. Server settings (`.env.production` in the repository root on the server)

```
AI_PROVIDER=openai
AI_MODEL=<the model name agreed with the owner>
AI_API_KEY=<the secret key>
# Optional: an OpenAI-compatible endpoint other than https://api.openai.com/v1
AI_API_BASE=
AI_TIMEOUT=45s
AI_RETRIES=2
```

`openai` is the only provider the API accepts today (any OpenAI-compatible endpoint works through `AI_API_BASE`). The API refuses
to start if `AI_PROVIDER=openai` is set without a model and a key.

Restart the API and worker so they read it:

* native deploy (EC2): `sudo systemctl restart mise-api mise-worker` (or `./infrastructure/native/mise.sh update`);
* Docker: `docker compose -f docker-compose.prod.yml up -d api worker`.

Keep the file private (`chmod 600 .env.production`) and never commit it.

## 2. Admin console (owner)

Intelligence → Command center → **AI settings**: turn AI on, set the monthly budget (US$), the provider's input and output prices
per million tokens (from its price list) and the approval reference. AI stays unavailable until all of these are set, and stops when
the month's budget is used. Usage, cost and every answer are logged under Intelligence → History.

Culinary intelligence has its own switch for the recipe review: Culinary → Policies & prices → Monitoring and documents → AI review.

## 3. Check

The command center's AI panel should say AI is available. Re-evaluate a recipe in Culinary → Recipe intelligence: its "AI
commercial review" section should be filled (or say "rejected" with the reason when the model wrote an unsupported figure).
