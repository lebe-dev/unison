<script lang="ts">
  import { SvelteSet } from "svelte/reactivity";
  import { t } from "./i18n";
  import { HIDDEN, sensitiveSpans } from "./sensitive";

  let {
    text,
    enabled = true,
  }: {
    /** Text that may hold secrets. */
    text: string;
    /** False shows the text as it is. */
    enabled?: boolean;
  } = $props();

  interface Segment {
    text: string;
    sensitive: boolean;
  }

  let revealed = new SvelteSet<number>();

  const segments = $derived.by((): Segment[] => {
    if (!enabled || !text) {
      return [{ text, sensitive: false }];
    }
    const spans = sensitiveSpans(text);
    if (spans.length === 0) {
      return [{ text, sensitive: false }];
    }
    const parts: Segment[] = [];
    let cursor = 0;
    for (const span of spans) {
      if (span.start > cursor) {
        parts.push({ text: text.slice(cursor, span.start), sensitive: false });
      }
      parts.push({ text: text.slice(span.start, span.end), sensitive: true });
      cursor = span.end;
    }
    if (cursor < text.length) {
      parts.push({ text: text.slice(cursor), sensitive: false });
    }
    return parts;
  });

  $effect(() => {
    // A new text starts with every secret hidden.
    void text;
    revealed.clear();
  });

  function toggle(index: number): void {
    if (revealed.has(index)) {
      revealed.delete(index);
    } else {
      revealed.add(index);
    }
  }
</script>

{#each segments as segment, index (index)}
  {#if segment.sensitive}
    {@const shown = revealed.has(index)}
    <button
      class="spoiler"
      type="button"
      aria-label={t(shown ? "sensitive.hideAria" : "sensitive.revealAria")}
      aria-expanded={shown}
      title={t(shown ? "sensitive.hideTitle" : "sensitive.revealTitle")}
      onclick={() => toggle(index)}
    >
      {shown ? segment.text : HIDDEN}
    </button>
  {:else}{segment.text}{/if}
{/each}

<style>
  .spoiler {
    display: inline;
    margin: 0;
    padding: 0 0.25rem;
    border: 0;
    border-radius: 4px;
    color: var(--foreground);
    background-color: var(--surface-soft);
    box-shadow: inset 0 0 0 1px var(--separator);
    font: inherit;
    line-height: inherit;
    cursor: pointer;
  }

  .spoiler:hover {
    background-color: var(--hover);
  }

  .spoiler:focus-visible {
    outline: 2px solid color-mix(in srgb, var(--accent) 45%, transparent);
    outline-offset: 1px;
  }
</style>
