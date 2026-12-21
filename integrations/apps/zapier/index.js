'use strict'
// The Owletly Zapier integration (founders' NEW-27 "publish official Zapier, Make and n8n apps", D-1109; alpha-plan
// P2r). A scaffold: not published until Lumetrix owns the Zapier developer account and Zapier's review passes
// (integrations/apps/README.md lists what the review needs).
const authentication = require('./authentication')
const { addAuth, handleErrors } = require('./lib/owletly')
const { newOrder, orderDispatched, lowStock } = require('./triggers/hooks')
const { createOrder, adjustStock } = require('./creates/actions')
const { findProduct, findOrder } = require('./searches/searches')

let platformVersion = '17.9.0'
try {
  platformVersion = require('zapier-platform-core').version
} catch {
  // the unit tests run without the Zapier runtime
}

module.exports = {
  version: require('./package.json').version,
  platformVersion,
  authentication,
  beforeRequest: [addAuth],
  afterResponse: [handleErrors],
  triggers: { [newOrder.key]: newOrder, [orderDispatched.key]: orderDispatched, [lowStock.key]: lowStock },
  creates: { [createOrder.key]: createOrder, [adjustStock.key]: adjustStock },
  searches: { [findProduct.key]: findProduct, [findOrder.key]: findOrder },
}
