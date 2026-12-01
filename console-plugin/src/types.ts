import type {
  K8sGroupVersionKind,
  K8sModel,
  K8sResourceCommon,
} from '@openshift-console/dynamic-plugin-sdk';

export const I18N = 'plugin__usbredir-plugin';
export const GROUP = 'usbredir.openshift.works';
export const VERSION = 'v1alpha1';
export const CONFIG_NAME = 'cluster';
export const ANNOTATION_ALLOWED_NAMESPACES = `${GROUP}/allowed-namespaces`;

const model = (kind: string, plural: string, label: string, namespaced: boolean): K8sModel => ({
  apiGroup: GROUP,
  apiVersion: VERSION,
  kind,
  plural,
  abbr: kind.replace(/[a-z]/g, ''),
  label,
  labelPlural: `${label}s`,
  namespaced,
});
const gvk = (m: K8sModel): K8sGroupVersionKind => ({
  group: GROUP,
  version: VERSION,
  kind: m.kind,
});

export const USBDeviceModel = model('USBDevice', 'usbdevices', 'USB device', false);
export const USBRedirectionModel = model(
  'USBRedirection',
  'usbredirections',
  'USB redirection',
  true,
);
export const USBRedirConfigModel = model('USBRedirConfig', 'usbredirconfigs', 'USB redirection configuration', false);
export const USBDeviceGVK = gvk(USBDeviceModel);
export const USBRedirectionGVK = gvk(USBRedirectionModel);
export const USBRedirConfigGVK = gvk(USBRedirConfigModel);

export type USBDeviceKind = K8sResourceCommon & {
  status?: {
    nodeName?: string;
    busID?: string;
    vendorID?: string;
    productID?: string;
    manufacturer?: string;
    product?: string;
    serial?: string;
    deviceClass?: string;
    speed?: string;
    interfaces?: { number: number; class: string; driver?: string }[];
    redirection?: { namespace: string; name: string; vmName: string; since: string };
    message?: string;
  };
};

export type DeviceSelector = {
  name?: string;
  vendorID?: string;
  productID?: string;
  serial?: string;
  nodeName?: string;
};

export type USBRedirectionKind = K8sResourceCommon & {
  spec: { vmName: string; device: DeviceSelector };
  status?: {
    phase?: 'Pending' | 'Connecting' | 'Attached';
    message?: string;
    deviceName?: string;
    nodeName?: string;
    busID?: string;
    vendorID?: string;
    productID?: string;
  };
};

export type DevicePolicy = {
  vendorID: string;
  productID?: string;
  serial?: string;
  nodeName?: string;
  namespaces: string[];
};

export type USBRedirConfigKind = K8sResourceCommon & {
  spec?: {
    nodeSelector?: Record<string, string>;
    devicePolicies?: DevicePolicy[];
  };
  status?: { desiredAgents?: number; readyAgents?: number };
};

export type VMKind = K8sResourceCommon & {
  spec?: { template?: { spec?: { domain?: { devices?: { clientPassthrough?: object } } } } };
};

export const VirtualMachineModel: K8sModel = {
  apiGroup: 'kubevirt.io',
  apiVersion: 'v1',
  kind: 'VirtualMachine',
  plural: 'virtualmachines',
  abbr: 'VM',
  label: 'VirtualMachine',
  labelPlural: 'VirtualMachines',
  namespaced: true,
};

/** Whether the VM is configured with USB redirection slots (KubeVirt's clientPassthrough). */
export const hasUSBRedirection = (vm?: VMKind): boolean =>
  !!vm?.spec?.template?.spec?.domain?.devices?.clientPassthrough;

/** The JSON patch that gives a VM its USB redirection slots. It applies at the next restart. */
export const enableUSBRedirectionPatch = (vm: VMKind) =>
  vm.spec?.template?.spec?.domain?.devices
    ? [{ op: 'add', path: '/spec/template/spec/domain/devices/clientPassthrough', value: {} }]
    : [{ op: 'add', path: '/spec/template/spec/domain/devices', value: { clientPassthrough: {} } }];

/** Namespaces whose VMs may use the device: [] for none, ['*'] for all. */
export const allowedNamespaces = (d: USBDeviceKind): string[] =>
  (d.metadata?.annotations?.[ANNOTATION_ALLOWED_NAMESPACES] ?? '').split(',').filter(Boolean);

export const isAllowed = (d: USBDeviceKind, namespace: string): boolean => {
  const ns = allowedNamespaces(d);
  return ns.includes('*') || ns.includes(namespace);
};

export const deviceID = (s?: { vendorID?: string; productID?: string }): string =>
  s?.vendorID ? `${s.vendorID}:${s.productID ?? '*'}` : '-';

export const deviceTitle = (d?: USBDeviceKind): string =>
  [d?.status?.manufacturer, d?.status?.product].filter(Boolean).join(' ') || deviceID(d?.status);

/** USB device class codes worth a name; a license dongle is usually HID or vendor specific. */
export const className = (code?: string): string =>
  ({
    '00': 'Composite',
    '02': 'Communications',
    '03': 'HID',
    '08': 'Mass storage',
    '0b': 'Smart card',
    e0: 'Wireless',
    ef: 'Composite',
    ff: 'Vendor specific',
  })[code ?? ''] ?? code ?? '-';
