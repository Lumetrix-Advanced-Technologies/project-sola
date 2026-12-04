"""owletly-brain — the conversational brain of owlKEEPER (Owletly's AI sales agent) and the voice script generator for
owlERP Shield.

Everything in this package works fully offline (deterministic rule/lexicon based NLP). Claude is
only used for reply generation when ``ANTHROPIC_API_KEY`` is set, and every LLM reply passes a
fact guardrail before it is returned.
"""

__version__ = "0.1.0"
SERVICE_NAME = "owletly-brain"
