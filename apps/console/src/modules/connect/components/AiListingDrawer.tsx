import { useOwletlyQuery } from '@owletly/sdk/react'
import type { Connection } from '@owletly/sdk/modules/connect'
import { stock, stockKeys } from '@owletly/sdk/modules/stock'
import { Drawer, SkeletonText } from '@owletly/ui'
import { ListingWriter } from '../../stock/components/channels/ListingWriter'
import { connectionName } from '../lib/platforms'
import { ProblemNotice } from '../lib/problem'

/**
 * "Write with AI" for one product on one channel (Apps & channels → Listings): the AI listing writer locked to this
 * connection. A listing points at a variant or a standalone product; drafts are written for the product as a whole, so
 * a variant is resolved to its template first.
 */
export function AiListingDrawer({ connection: c, productId, canManage, onClose }: { connection: Connection; productId: string | null; canManage: boolean; onClose: () => void }) {
  const open = Boolean(productId)
  const p = useOwletlyQuery(stockKeys.product(productId ?? ''), (cl, { signal }) => stock.getProduct(cl, productId!, { signal }), { enabled: open, staleTime: 60_000 })
  const parentId = p.data?.parent_id ?? null
  const parent = useOwletlyQuery(stockKeys.product(parentId ?? ''), (cl, { signal }) => stock.getProduct(cl, parentId!, { signal }), { enabled: open && Boolean(parentId), staleTime: 60_000 })
  const template = parentId ? parent.data : p.data
  const loading = p.isPending || (Boolean(parentId) && parent.isPending)
  const error = p.error ?? parent.error

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={600}
      title={template ? `Listing copy: ${template.name}` : 'Listing copy'}
      description={`For ${connectionName(c)}. Written from your product’s facts; nothing goes live until you approve and publish it.`}
    >
      <div className="px-5 py-4">
        {!open ? null : error ? (
          <ProblemNotice error={error} title="The product could not be loaded" onRetry={() => void (p.error ? p.refetch() : parent.refetch())} />
        ) : loading || !template ? (
          <SkeletonText lines={5} label="Loading the product" />
        ) : (
          <ListingWriter key={template.id} productIds={[template.id]} connections={[c]} lockConnection={c} canManage={canManage} framed={false} />
        )}
      </div>
    </Drawer>
  )
}
