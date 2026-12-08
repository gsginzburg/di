package di

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type poolConfiguration struct {
	URL      string
	MaxConns int
}

type configuredPrototype struct {
	_             Scope `di.scope:"prototype"`
	configuration *poolConfiguration
}

func (p *configuredPrototype) Configure(configuration *poolConfiguration) error {
	p.configuration = configuration
	return nil
}

type configurationLookupBean struct {
	prototype *configuredPrototype
}

func (b *configurationLookupBean) Configure(*poolConfiguration) error {
	prototype, err := GetInstanceSafe("prototype")
	if err == nil {
		b.prototype = prototype.(*configuredPrototype)
	}
	return err
}

// Configure is a lifecycle callback, so it may look up beans whose own
// Configure has not run yet without deadlocking the container.
func TestConfigureCanLookUpConfiguredBeans(t *testing.T) {
	defer resetContainer()
	configuration := &poolConfiguration{URL: "postgres://db"}
	require.NoError(t, RegisterBeanConfiguration(configuration))
	_, err := RegisterBean("bean", reflect.TypeFor[*configurationLookupBean]())
	require.NoError(t, err)
	_, err = RegisterBean("prototype", reflect.TypeFor[*configuredPrototype]())
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- InitializeContainer() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Configure deadlocked on a bean lookup")
	}
	require.Same(t, configuration, GetInstance("bean").(*configurationLookupBean).prototype.configuration)
}

// Close clears registrations for a fresh cycle, so the next cycle can register
// a configuration of the same type and its beans must receive the new value.
func TestCloseClearsConfigurations(t *testing.T) {
	defer resetContainer()
	for _, url := range []string{"postgres://first", "postgres://second"} {
		configuration := &poolConfiguration{URL: url}
		require.NoError(t, RegisterBeanConfiguration(configuration))
		_, err := RegisterBean("prototype", reflect.TypeFor[*configuredPrototype]())
		require.NoError(t, err)
		require.NoError(t, InitializeContainer())
		require.Same(t, configuration, GetInstance("prototype").(*configuredPrototype).configuration)
		Close()
	}
}
