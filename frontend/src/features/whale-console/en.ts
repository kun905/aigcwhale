import type zh from './zh'

export default {
  workspace: 'Workspace',
  management: 'Management',
  subscriptionAccount: 'Subscription account',
  recentOrders: 'Recent orders',
  allOrders: 'All orders',
  unavailable: 'Unable to load orders',
  retry: 'Retry',
  estimatedBalance: 'Balance after top-up'
} satisfies Record<keyof typeof zh, string>
