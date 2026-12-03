import { FC } from 'react';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate } from 'react-router';
import {
  Alert,
  Button,
  EmptyState,
  EmptyStateBody,
  Flex,
  PageSection,
  Popover,
  Spinner,
  Tab,
  Tabs,
  TabTitleText,
  Title,
} from '@patternfly/react-core';
import { HelpIcon } from '@patternfly/react-icons';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';
import { K8sResourceCommon, useK8sWatchResource } from '@openshift-console/dynamic-plugin-sdk';
import { I18N } from '../types';
import USBDevicesTab from './USBDevicesTab';

/** Where the page lives. The KubeVirt plugin owns this path; see the comment on the page. */
export const HARDWARE_DEVICES_PATH = '/hardwaredevices';

type PermittedDevice = {
  resourceName?: string;
  pciDeviceSelector?: string;
  pciVendorSelector?: string;
  mdevNameSelector?: string;
};
type PermittedHostDevices = {
  pciHostDevices?: PermittedDevice[];
  mediatedDevices?: PermittedDevice[];
};
type HyperConvergedKind = K8sResourceCommon & {
  spec?: {
    permittedHostDevices?: PermittedHostDevices;
    // Where the v1 API keeps it.
    virtualization?: { permittedHostDevices?: PermittedHostDevices };
  };
};

type Row = { resourceName?: string; selector?: string };

/** The table the KubeVirt plugin shows for PCI host devices and for mediated devices. */
const PermittedDevicesTab: FC<{ rows?: Row[]; loaded: boolean; error?: unknown }> = ({
  rows,
  loaded,
  error,
}) => {
  const { t } = useTranslation(I18N);
  if (error) {
    return (
      <Alert variant="danger" isInline title={t('Unable to read the HyperConverged configuration')}>
        {(error as Error)?.message ?? String(error)}
      </Alert>
    );
  }
  if (!loaded) {
    return <Spinner size="lg" />;
  }
  if (!rows?.length) {
    return (
      <EmptyState titleText={t('No hardware devices found')} headingLevel="h3">
        <EmptyStateBody>
          {t('Devices listed under permittedHostDevices of the HyperConverged resource show up here.')}
        </EmptyStateBody>
      </EmptyState>
    );
  }
  return (
    <Table aria-label={t('Hardware devices page table')} data-test="hardware-devices-page-table">
      <Thead>
        <Tr>
          <Th width={20}>{t('Device name')}</Th>
          <Th>{t('Selector')}</Th>
        </Tr>
      </Thead>
      <Tbody>
        {rows.map((r, i) => (
          <Tr key={`${r.resourceName}-${r.selector}-${i}`}>
            <Td dataLabel={t('Device name')}>{r.resourceName ?? '-'}</Td>
            <Td dataLabel={t('Selector')}>{r.selector ?? '-'}</Td>
          </Tr>
        ))}
      </Tbody>
    </Table>
  );
};

type TabKey = 'pci' | 'mediated' | 'usb';
const TAB_PATHS: Record<TabKey, string> = {
  pci: HARDWARE_DEVICES_PATH,
  mediated: `${HARDWARE_DEVICES_PATH}/mediated`,
  usb: `${HARDWARE_DEVICES_PATH}/usb`,
};

/**
 * Compute > Hardware devices, with a USB devices tab.
 *
 * The page belongs to the KubeVirt plugin, which gives it a fixed list of two tabs and no
 * extension point. To add a third, this plugin registers the exact paths of the page, which
 * the console prefers over the KubeVirt plugin's prefix route, and draws the whole page:
 * the two original tabs are rebuilt here from the same data, the HyperConverged resource.
 * If the KubeVirt plugin changes its page, this copy has to follow.
 */
const HardwareDevicesPage: FC = () => {
  const { t } = useTranslation(I18N);
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const path = pathname.replace(/\/+$/, '');
  const active: TabKey = path.endsWith('/usb') ? 'usb' : path.endsWith('/mediated') ? 'mediated' : 'pci';

  const [hcs, hcLoaded, hcError] = useK8sWatchResource<HyperConvergedKind[]>({
    groupVersionKind: { group: 'hco.kubevirt.io', version: 'v1beta1', kind: 'HyperConverged' },
    isList: true,
  });
  const spec = hcs?.[0]?.spec;
  const permitted = spec?.permittedHostDevices ?? spec?.virtualization?.permittedHostDevices;

  return (
    <>
      <PageSection hasBodyWrapper={false}>
        <Flex alignItems={{ default: 'alignItemsCenter' }} gap={{ default: 'gapSm' }}>
          <Title headingLevel="h1">{t('Hardware devices')}</Title>
          <Popover
            position="right"
            bodyContent={t(
              'Various types of hardware devices are assigned to virtual machines in the cluster',
            )}
          >
            <Button variant="plain" aria-label={t('Help')} icon={<HelpIcon />} />
          </Popover>
        </Flex>
      </PageSection>
      <Tabs
        component="nav"
        usePageInsets
        activeKey={active}
        onSelect={(_e, key) => navigate(TAB_PATHS[key as TabKey])}
        aria-label={t('Hardware devices')}
      >
        <Tab eventKey="pci" title={<TabTitleText>{t('PCI host devices')}</TabTitleText>} />
        <Tab eventKey="mediated" title={<TabTitleText>{t('Mediated devices')}</TabTitleText>} />
        <Tab eventKey="usb" title={<TabTitleText>{t('USB devices')}</TabTitleText>} />
      </Tabs>
      {active === 'usb' ? (
        <USBDevicesTab />
      ) : (
        <PageSection hasBodyWrapper={false}>
          <PermittedDevicesTab
            loaded={hcLoaded}
            error={hcError}
            rows={
              active === 'pci'
                ? permitted?.pciHostDevices?.map((d) => ({
                    resourceName: d.resourceName,
                    selector: d.pciVendorSelector || d.pciDeviceSelector,
                  }))
                : permitted?.mediatedDevices?.map((d) => ({
                    resourceName: d.resourceName,
                    selector: d.mdevNameSelector,
                  }))
            }
          />
        </PageSection>
      )}
    </>
  );
};

export default HardwareDevicesPage;
