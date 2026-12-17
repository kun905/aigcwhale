import type zh from './zh'

export default {
  enter: 'Try unified theme',
  leave: 'Classic UI',
  switchingLocked: 'Finish the current action before switching interfaces',
  workspace: 'Workspace',
  management: 'Management',
  subscriptionAccount: 'Subscription account',
  recentOrders: 'Recent orders',
  allOrders: 'All orders',
  unavailable: 'Unable to load orders',
  retry: 'Retry',
  estimatedBalance: 'Balance after top-up'
} satisfies Record<keyof typeof zh, string>
