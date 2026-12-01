import { FC, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Content,
  EmptyState,
  EmptyStateActions,
  EmptyStateBody,
  EmptyStateFooter,
  Flex,
  FlexItem,
  Label,
  PageSection,
  Spinner,
  Title,
} from '@patternfly/react-core';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';
import {
  k8sDelete,
  k8sPatch,
  ResourceLink,
  useAccessReview,
  useK8sWatchResource,
} from '@openshift-console/dynamic-plugin-sdk';
import AttachUSBModal from './AttachUSBModal';
import {
  deviceID,
  deviceTitle,
  enableUSBRedirectionPatch,
  GROUP,
  hasUSBRedirection,
  I18N,
  USBDeviceGVK,
  USBDeviceKind,
  USBRedirectionGVK,
  USBRedirectionKind,
  USBRedirectionModel,
  VirtualMachineModel,
  VMKind,
} from '../types';

const phaseColor = (phase?: string) =>
  phase === 'Attached' ? 'green' : phase === 'Connecting' ? 'blue' : 'orange';

const errorText = (e: unknown) => (e as Error)?.message ?? String(e);

/** "USB devices" tab of a virtual machine: the node USB devices plugged into it. */
const VMUSBTab: FC<{ obj: VMKind }> = ({ obj: vm }) => {
  const { t } = useTranslation(I18N);
  const vmName = vm?.metadata?.name ?? '';
  const namespace = vm?.metadata?.namespace ?? '';
  const [attaching, setAttaching] = useState(false);
  const [error, setError] = useState<string>();

  const [all, loaded, loadError] = useK8sWatchResource<USBRedirectionKind[]>(
    namespace ? { groupVersionKind: USBRedirectionGVK, isList: true, namespace } : null,
  );
  // Only for the devices' names; users who may not list the inventory still see the IDs.
  const [devices] = useK8sWatchResource<USBDeviceKind[]>({
    groupVersionKind: USBDeviceGVK,
    isList: true,
  });
  const [canEdit] = useAccessReview({
    group: GROUP,
    resource: USBRedirectionModel.plural,
    verb: 'create',
    namespace,
  });

  const redirections = (all ?? [])
    .filter((r) => r.spec?.vmName === vmName)
    .sort((a, b) => (a.metadata?.name ?? '').localeCompare(b.metadata?.name ?? ''));
  const device = (r: USBRedirectionKind) =>
    (devices ?? []).find((d) => d.metadata?.name === r.status?.deviceName);

  const act = async (action: () => Promise<unknown>) => {
    setError(undefined);
    try {
      await action();
    } catch (e) {
      setError(errorText(e));
    }
  };
  const detach = (r: USBRedirectionKind) =>
    act(() => k8sDelete({ model: USBRedirectionModel, resource: r }));
  const enable = () =>
    act(() =>
      k8sPatch({ model: VirtualMachineModel, resource: vm, data: enableUSBRedirectionPatch(vm) }),
    );

  const attachButton = (
    <Button variant="primary" onClick={() => setAttaching(true)} isDisabled={!canEdit}>
      {t('Attach USB device')}
    </Button>
  );

  return (
    <PageSection>
      <Flex justifyContent={{ default: 'justifyContentSpaceBetween' }}>
        <FlexItem>
          <Title headingLevel="h2">{t('USB devices')}</Title>
          <Content component="small">
            {t(
              'USB devices plugged into cluster nodes, redirected to this virtual machine. The guest sees an ordinary USB device and needs no extra software. The virtual machine can run on any node.',
            )}
          </Content>
        </FlexItem>
        {redirections.length > 0 && <FlexItem>{attachButton}</FlexItem>}
      </Flex>

      {error && <Alert variant="danger" isInline title={error} style={{ marginTop: 16 }} />}
      {redirections.length > 0 && !hasUSBRedirection(vm) && (
        <Alert
          variant="warning"
          isInline
          title={t('USB redirection is not enabled for this virtual machine')}
          style={{ marginTop: 16 }}
          actionLinks={
            <Button variant="link" isInline onClick={enable}>
              {t('Enable USB redirection')}
            </Button>
          }
        >
          {t(
            'The virtual machine needs USB redirection slots (clientPassthrough) before a device can be plugged in. Enabling adds them to its configuration; they exist after the next restart.',
          )}
        </Alert>
      )}
      {loadError ? (
        <Alert
          variant="danger"
          isInline
          title={t('Unable to load USB redirections')}
          style={{ marginTop: 16 }}
        >
          {errorText(loadError)}
        </Alert>
      ) : !loaded ? (
        <Spinner size="lg" />
      ) : redirections.length === 0 ? (
        <EmptyState titleText={t('No USB device attached')} headingLevel="h3">
          <EmptyStateBody>
            {t(
              'Attach a USB device, such as a license key, that is plugged into one of the cluster nodes.',
            )}
          </EmptyStateBody>
          <EmptyStateFooter>
            <EmptyStateActions>{attachButton}</EmptyStateActions>
          </EmptyStateFooter>
        </EmptyState>
      ) : (
        <Table aria-label={t('USB devices')} variant="compact" style={{ marginTop: 16 }}>
          <Thead>
            <Tr>
              <Th>{t('Name')}</Th>
              <Th>{t('Device')}</Th>
              <Th>{t('ID')}</Th>
              <Th>{t('Plugged into node')}</Th>
              <Th>{t('Status')}</Th>
              <Th screenReaderText={t('Actions')} />
            </Tr>
          </Thead>
          <Tbody>
            {redirections.map((r) => {
              const st = r.status ?? {};
              const sel = r.spec.device;
              return (
                <Tr key={r.metadata?.uid}>
                  <Td dataLabel={t('Name')}>
                    <ResourceLink
                      groupVersionKind={USBRedirectionGVK}
                      name={r.metadata?.name}
                      namespace={namespace}
                    />
                  </Td>
                  <Td dataLabel={t('Device')}>
                    {device(r) ? deviceTitle(device(r)) : (st.deviceName ?? '-')}
                  </Td>
                  <Td dataLabel={t('ID')}>
                    {st.vendorID ? deviceID(st) : sel.name ? sel.name : deviceID(sel)}
                    {sel.serial && <Content component="small">{sel.serial}</Content>}
                  </Td>
                  <Td dataLabel={t('Plugged into node')}>
                    {st.nodeName ? (
                      <>
                        <ResourceLink kind="Node" name={st.nodeName} />
                        <Content component="small">{t('port {{port}}', { port: st.busID })}</Content>
                      </>
                    ) : (
                      '-'
                    )}
                  </Td>
                  <Td dataLabel={t('Status')}>
                    <Label color={phaseColor(st.phase)}>{st.phase ?? 'Pending'}</Label>
                    {st.message && <Content component="small">{st.message}</Content>}
                  </Td>
                  <Td isActionCell>
                    <Button
                      variant="secondary"
                      isDanger
                      onClick={() => detach(r)}
                      isDisabled={!canEdit}
                    >
                      {t('Detach')}
                    </Button>
                  </Td>
                </Tr>
              );
            })}
          </Tbody>
        </Table>
      )}
      {attaching && (
        <AttachUSBModal vm={vm} redirections={all ?? []} onClose={() => setAttaching(false)} />
      )}
    </PageSection>
  );
};

export default VMUSBTab;
