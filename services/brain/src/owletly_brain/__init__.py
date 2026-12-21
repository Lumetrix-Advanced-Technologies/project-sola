"""owletly-brain — the conversational brain of owlKEEPER (Owletly's AI sales agent) and the voice script generator for
owlERP Shield.

Everything in this package works fully offline (deterministic rule/lexicon based NLP). A language model is only
used for reply phrasing when a backend is configured (a self-hosted OpenAI-compatible server, a cheap API or Claude:
:mod:`owletly_brain.providers.chain`), and every model reply passes a fact guardrail before it is returned.
"""

__version__ = "0.1.0"
SERVICE_NAME = "owletly-brain"
