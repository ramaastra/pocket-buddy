import assert from 'node:assert/strict';
import { test } from 'node:test';
import { getDocumentTitle, getPageTitle } from '../app/document-title.ts';

test('returns the page specific title for primary app and authentication routes', () => {
  const titles = new Map([
    ['/', 'Overview'],
    ['/transactions', 'Transactions'],
    ['/transactions/new', 'Add transaction'],
    ['/transactions/recently-deleted', 'Recently deleted'],
    ['/transactions/transaction-1', 'Transaction details'],
    ['/budgets', 'Budgets'],
    ['/budgets/new', 'Create a budget'],
    ['/budgets/budget-1', 'Budget details'],
    ['/recurring', 'Recurring'],
    ['/recurring/new', 'New recurring schedule'],
    ['/recurring/review', 'Pending occurrences'],
    ['/recurring/schedule-1', 'Schedule details'],
    ['/categories', 'Categories'],
    ['/categories/new', 'Add category'],
    ['/categories/category-1', 'Category details'],
    ['/settings', 'Settings'],
    ['/settings/account', 'Account & security'],
    ['/sign-in', 'Welcome back'],
    ['/sign-up', 'Create your account'],
    ['/verify-email', 'Check your inbox'],
    ['/forgot-password', 'Reset your password'],
    ['/reset-password', 'Choose a new password'],
  ]);

  for (const [path, title] of titles) assert.equal(getPageTitle(path), title, path);
});

test('appends the Pocket Buddy brand and keeps the generic fallback concise', () => {
  assert.equal(getDocumentTitle('Transactions'), 'Transactions · Pocket Buddy');
  assert.equal(getDocumentTitle('Pocket Buddy'), 'Pocket Buddy');
});
