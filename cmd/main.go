// usbredir-operator is both the operator ("manager") and the per-node agent ("agent").
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	usbv1 "github.com/nr3v0/usbredir-operator/api/v1alpha1"
	"github.com/nr3v0/usbredir-operator/internal/agent"
	"github.com/nr3v0/usbredir-operator/internal/controller"
	"github.com/nr3v0/usbredir-operator/internal/redirect"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: usbredir-operator manager|agent [flags]")
		os.Exit(2)
	}
	ctrl.SetLogger(zap.New())
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	var err error
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "manager":
		err = runManager(args)
	case "agent":
		err = runAgent(args)
	case "redirect":
		err = runRedirect(args)
	default:
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if err != nil {
		slog.Error("exiting", "error", err.Error())
		os.Exit(1)
	}
}

func runAgent(args []string) error {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	o := agent.Options{NodeName: os.Getenv("NODE_NAME")}
	fs.StringVar(&o.SysRoot, "sys", "/sys", "sysfs mount")
	fs.DurationVar(&o.Interval, "interval", 3*time.Second, "how often to look for plugged and unplugged devices")
	fs.DurationVar(&o.Retry, "retry", 5*time.Second, "how long to wait before plugging a device into its VM again")
	_ = fs.Parse(args)
	if o.NodeName == "" {
		return fmt.Errorf("NODE_NAME must be set")
	}
	return agent.Run(ctrl.SetupSignalHandler(), o)
}

func runManager(args []string) error {
	fs := flag.NewFlagSet("manager", flag.ExitOnError)
	var leaderElect bool
	fs.BoolVar(&leaderElect, "leader-elect", true, "run only one active manager")
	_ = fs.Parse(args)
	namespace := os.Getenv("POD_NAMESPACE")
	if namespace == "" {
		return fmt.Errorf("POD_NAMESPACE must be set")
	}

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(usbv1.AddToScheme(scheme))

	cfg := ctrl.GetConfigOrDie()
	// The agents run the image this manager runs, unless told otherwise.
	image, pullPolicy := os.Getenv("AGENT_IMAGE"), corev1.PullIfNotPresent
	if image == "" {
		c, err := client.New(cfg, client.Options{Scheme: scheme})
		if err != nil {
			return err
		}
		self := &corev1.Pod{}
		if err := c.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: os.Getenv("POD_NAME")}, self); err != nil {
			return fmt.Errorf("finding my own image (set AGENT_IMAGE to skip): %w", err)
		}
		image, pullPolicy = self.Spec.Containers[0].Image, self.Spec.Containers[0].ImagePullPolicy
	}

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                  scheme,
		Metrics:                 metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress:  ":8081",
		LeaderElection:          leaderElect,
		LeaderElectionID:        "usbredir-operator.usbredir.openshift.works",
		LeaderElectionNamespace: namespace,
		Cache: cache.Options{ByObject: map[client.Object]cache.ByObject{
			&appsv1.DaemonSet{}: {
				Namespaces: map[string]cache.Config{namespace: {}},
				Field:      fields.OneTermEqualSelector("metadata.name", controller.AgentName),
			},
		}},
	})
	if err != nil {
		return err
	}
	if err := (&controller.ConfigReconciler{Client: mgr.GetClient(), Namespace: namespace, AgentImage: image, AgentPullPolicy: pullPolicy}).SetupWithManager(mgr); err != nil {
		return err
	}
	if err := (&controller.RedirectionReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return err
	}
	_ = mgr.AddHealthzCheck("healthz", healthz.Ping)
	_ = mgr.AddReadyzCheck("readyz", healthz.Ping)
	return mgr.Start(ctrl.SetupSignalHandler())
}

// runRedirect redirects one device to one VM, by hand. For trying things out.
func runRedirect(args []string) error {
	fs := flag.NewFlagSet("redirect", flag.ExitOnError)
	var t redirect.Target
	fs.StringVar(&t.Namespace, "namespace", "", "namespace of the virtual machine")
	fs.StringVar(&t.VMI, "vm", "", "name of the virtual machine")
	fs.IntVar(&t.BusNum, "bus", 0, "USB bus number of the device")
	fs.IntVar(&t.DevNum, "dev", 0, "USB device number of the device")
	_ = fs.Parse(args)
	d, err := redirect.NewDialer(ctrl.GetConfigOrDie())
	if err != nil {
		return err
	}
	return d.Run(ctrl.SetupSignalHandler(), t, func() { slog.Info("redirecting", "vm", t.VMI) })
}
