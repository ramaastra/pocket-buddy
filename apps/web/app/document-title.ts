const productName = 'Pocket Buddy';

export function getPageTitle(path: string) {
  if (path === '/') return 'Overview';
  if (path === '/transactions/new') return 'Add transaction';
  if (path === '/transactions/recently-deleted') return 'Recently deleted';
  if (path.startsWith('/transactions/')) return 'Transaction details';
  if (path === '/transactions') return 'Transactions';
  if (path === '/budgets/new') return 'Create a budget';
  if (path.startsWith('/budgets/')) return 'Budget details';
  if (path === '/budgets') return 'Budgets';
  if (path === '/recurring/new') return 'New recurring schedule';
  if (path === '/recurring/review') return 'Pending occurrences';
  if (path.startsWith('/recurring/')) return 'Schedule details';
  if (path === '/recurring') return 'Recurring';
  if (path === '/categories/new') return 'Add category';
  if (path.startsWith('/categories/')) return 'Category details';
  if (path === '/categories') return 'Categories';
  if (path === '/settings/account') return 'Account & security';
  if (path === '/settings') return 'Settings';
  return ({ '/sign-in': 'Welcome back', '/sign-up': 'Create your account', '/verify-email': 'Check your inbox', '/forgot-password': 'Reset your password', '/reset-password': 'Choose a new password' } as Record<string, string>)[path] ?? productName;
}

export function getDocumentTitle(pageTitle: string) {
  return pageTitle === productName ? productName : `${pageTitle} · ${productName}`;
}
