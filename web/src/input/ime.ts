/**
 * Mobile virtual keyboard / Vietnamese IME (Telex / VNI) handler using a hidden <textarea>.
 *
 * Uses a single sentinel space (' ') inside the textarea so pressing Backspace on an
 * "empty" box still triggers a deletion event on iOS Safari and Android Gboard/Laban Key.
 */
export interface ImeHandlers {
  onText: (text: string) => void;
  onKey: (code: string) => void;
  onComposingChange?: (composing: boolean) => void;
}

const SENTINEL = ' ';

export function attachMobileIme(el: HTMLTextAreaElement, handlers: ImeHandlers): () => void {
  let composing = false;

  const resetSentinel = () => {
    el.value = SENTINEL;
    try {
      el.setSelectionRange(1, 1);
    } catch {
      // ignore
    }
  };
  resetSentinel();

  const onCompStart = () => {
    composing = true;
    handlers.onComposingChange?.(true);
  };

  const onCompEnd = (e: CompositionEvent) => {
    composing = false;
    handlers.onComposingChange?.(false);
    const committed = e.data || el.value.replace(SENTINEL, '');
    if (committed) {
      handlers.onText(committed);
    }
    resetSentinel();
  };

  const onBeforeInput = (e: InputEvent) => {
    if (composing) return;
    if (e.inputType === 'deleteContentBackward') {
      e.preventDefault();
      handlers.onKey('Backspace');
      resetSentinel();
      return;
    }
    if (e.inputType === 'insertLineBreak' || e.inputType === 'insertParagraph') {
      e.preventDefault();
      handlers.onKey('Enter');
      resetSentinel();
    }
  };

  const onInput = () => {
    if (composing) return;
    const val = el.value;
    if (val === '') {
      // Fallback for keyboards that bypass beforeinput on Backspace
      handlers.onKey('Backspace');
      resetSentinel();
      return;
    }
    const text = val.startsWith(SENTINEL) ? val.slice(1) : val;
    if (text === '\n') {
      handlers.onKey('Enter');
      resetSentinel();
      return;
    }
    if (text.length > 0) {
      handlers.onText(text);
      resetSentinel();
    }
  };

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.defaultPrevented || composing) return;
    if (e.key === 'Backspace') {
      e.preventDefault();
      handlers.onKey('Backspace');
      resetSentinel();
    } else if (e.key === 'Enter') {
      e.preventDefault();
      handlers.onKey('Enter');
      resetSentinel();
    } else if (e.key === 'Tab') {
      e.preventDefault();
      handlers.onKey('Tab');
    }
  };

  el.addEventListener('compositionstart', onCompStart);
  el.addEventListener('compositionend', onCompEnd);
  el.addEventListener('beforeinput', onBeforeInput as EventListener);
  el.addEventListener('input', onInput);
  el.addEventListener('keydown', onKeyDown);

  return () => {
    el.removeEventListener('compositionstart', onCompStart);
    el.removeEventListener('compositionend', onCompEnd);
    el.removeEventListener('beforeinput', onBeforeInput as EventListener);
    el.removeEventListener('input', onInput);
    el.removeEventListener('keydown', onKeyDown);
  };
}
