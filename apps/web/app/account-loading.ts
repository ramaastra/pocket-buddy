export class AccountRequestGeneration {
  private generation = 0;

  begin() {
    const generation = ++this.generation;
    return {
      isCurrent: () => generation === this.generation,
      cancel: () => {
        if (generation === this.generation) this.generation += 1;
      },
    };
  }
}

export function accountBelongsToSession(accountUserId: string | null, sessionUserId: string | null) {
  return sessionUserId === null ? accountUserId === null : accountUserId === sessionUserId;
}

export function shouldShowAccountLoading(input: {
  sessionReady: boolean;
  loading: boolean;
  sessionUserId: string | null;
  accountUserId: string | null;
  dataMode: 'demo' | 'account' | null;
  hasError: boolean;
}) {
  if (!input.sessionReady) return true;
  if (input.hasError) return false;
  if (input.sessionUserId) {
    return input.loading || input.dataMode !== 'account' || !accountBelongsToSession(input.accountUserId, input.sessionUserId);
  }
  return input.dataMode !== 'demo' || !accountBelongsToSession(input.accountUserId, null);
}
