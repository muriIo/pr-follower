import { describe, expect, it } from 'vitest';
import { briefProviderKey } from './brief.models';

describe('briefProviderKey', () => {
  it('tells OpenAI itself from a server that speaks its API', () => {
    expect(briefProviderKey('openai', 'api.openai.com')).toBe('brief.provider.openai');
    expect(briefProviderKey('openai', 'ollama')).toBe('brief.provider.openai_compatible');
    expect(briefProviderKey('openai', '')).toBe('brief.provider.openai_compatible');
  });

  it('names the other providers, and any later one generically', () => {
    expect(briefProviderKey('anthropic', 'gw.acme.internal')).toBe('brief.provider.anthropic');
    expect(briefProviderKey('opencode', 'opencode.ai')).toBe('brief.provider.opencode');
    expect(briefProviderKey('gemini', '')).toBe('brief.provider.gemini');
    expect(briefProviderKey('nova', '')).toBe('brief.provider.other');
  });
});
