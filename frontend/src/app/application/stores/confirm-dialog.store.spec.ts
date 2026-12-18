import { TestBed } from '@angular/core/testing';
import { describe, expect, it } from 'vitest';
import { ConfirmDialogStore, ConfirmRequest } from './confirm-dialog.store';

const request = (title: string): ConfirmRequest => ({ tone: 'danger', title, body: 'b', confirm: 'Go' });

describe('ConfirmDialogStore', () => {
  it('shows one question and answers it with what the user chose', async () => {
    const store = TestBed.inject(ConfirmDialogStore);
    expect(store.request()).toBeNull();

    const yes = store.ask(request('one'));
    expect(store.request()?.title).toBe('one');
    store.answer(true);
    await expect(yes).resolves.toBe(true);
    expect(store.request()).toBeNull();

    const no = store.ask(request('two'));
    store.answer(false);
    await expect(no).resolves.toBe(false);
  });

  it('a new question declines the one still open, so nothing runs that the user did not confirm', async () => {
    const store = TestBed.inject(ConfirmDialogStore);
    const first = store.ask(request('first'));
    const second = store.ask(request('second'));
    await expect(first).resolves.toBe(false);
    expect(store.request()?.title).toBe('second');
    store.answer(true);
    await expect(second).resolves.toBe(true);
  });

  it('an answer with no question open does nothing', () => {
    const store = TestBed.inject(ConfirmDialogStore);
    expect(() => store.answer(true)).not.toThrow();
  });
});
