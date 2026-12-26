import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  columnsFor,
  connectPrinter,
  openBluetooth,
  openUsb,
  printerLink,
  printerSettings,
  resetPrinterForTests,
  restorePrinter,
  savePrinterSettings,
  sendToPrinter,
  type BtDevice,
  type UsbDevice,
} from './printer'

function usbDevice(over: Partial<UsbDevice> = {}): UsbDevice & { sent: Uint8Array[] } {
  const sent: Uint8Array[] = []
  return {
    vendorId: 0x0416,
    productId: 0x5011,
    serialNumber: 'XP-1',
    productName: 'XP-58',
    opened: false,
    configuration: {
      interfaces: [
        { interfaceNumber: 0, alternate: { interfaceClass: 3, endpoints: [{ endpointNumber: 1, direction: 'in', type: 'interrupt' }] } },
        { interfaceNumber: 1, alternate: { interfaceClass: 7, endpoints: [{ endpointNumber: 2, direction: 'in', type: 'bulk' }, { endpointNumber: 3, direction: 'out', type: 'bulk' }] } },
      ],
    },
    open: vi.fn(async () => undefined),
    selectConfiguration: vi.fn(async () => undefined),
    claimInterface: vi.fn(async () => undefined),
    transferOut: vi.fn(async (_ep: number, data: BufferSource) => {
      sent.push(new Uint8Array(data as ArrayBuffer))
    }),
    sent,
    ...over,
  }
}

afterEach(() => {
  resetPrinterForTests()
  window.localStorage.clear()
})

describe('the till’s receipt printer (WebUSB, Web Bluetooth)', () => {
  it('opens a USB printer on its printer-class bulk OUT endpoint and writes in pieces', async () => {
    const d = usbDevice()
    const link = await openUsb(d)
    expect(d.claimInterface).toHaveBeenCalledWith(1)
    await link.write(new Uint8Array(5000).fill(1))
    expect((d.transferOut as ReturnType<typeof vi.fn>).mock.calls.map(([ep, b]) => [ep, (b as Uint8Array).length])).toEqual([
      [3, 4096],
      [3, 904],
    ])
    await expect(openUsb(usbDevice({ configuration: { interfaces: [] } }))).rejects.toThrow('no printer output')
  })

  it('writes to a BLE printer’s first writable characteristic, 180 bytes at a time', async () => {
    const writes: number[] = []
    const dev: BtDevice = {
      id: 'bt-1',
      name: 'MTP-II',
      gatt: {
        connected: false,
        connect: async () => ({
          getPrimaryServices: async () => [
            {
              getCharacteristics: async () => [
                { properties: { write: false, writeWithoutResponse: false } },
                { properties: { write: true, writeWithoutResponse: true }, writeValueWithoutResponse: async (v: BufferSource) => void writes.push((v as Uint8Array).length) },
              ],
            },
          ],
        }),
      },
    }
    const link = await openBluetooth(dev)
    await link.write(new Uint8Array(400))
    expect([link.name, writes]).toEqual(['MTP-II', [180, 180, 40]])
  })

  it('connects once from the chooser, is remembered on this device and comes back without asking', async () => {
    const d = usbDevice()
    const nav = { usb: { requestDevice: vi.fn(async () => d), getDevices: vi.fn(async () => [d]) } }
    await connectPrinter('usb', nav)
    expect(nav.usb.requestDevice).toHaveBeenCalledWith({ filters: [] })
    expect(printerSettings()).toMatchObject({ kind: 'usb', device: { vendorId: 0x0416, productId: 0x5011, serialNumber: 'XP-1', name: 'XP-58' } })
    expect(await sendToPrinter(Uint8Array.of(1, 2))).toBe(true)

    resetPrinterForTests() // a new page: the settings come back from this browser, the link by getDevices
    expect(printerLink()).toBeNull()
    await restorePrinter(nav)
    expect(printerLink()?.name).toBe('XP-58')
    expect(nav.usb.requestDevice).toHaveBeenCalledTimes(1)
  })

  it('a printer that fails is dropped and the caller prints another way; the dialog needs no printer', async () => {
    const d = usbDevice({ transferOut: vi.fn(async () => Promise.reject(new Error('unplugged'))) })
    await connectPrinter('usb', { usb: { requestDevice: async () => d, getDevices: async () => [d] } })
    expect(await sendToPrinter(Uint8Array.of(1))).toBe(false)
    expect(printerLink()).toBeNull()
    savePrinterSettings({ kind: 'dialog' })
    expect(await sendToPrinter(Uint8Array.of(1))).toBe(false)
    expect(columnsFor(printerSettings(), 58)).toBe(32)
    expect(columnsFor({ ...printerSettings(), columns: 42 }, 80)).toBe(42)
  })
})
